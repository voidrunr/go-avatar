package s3

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/voidrunr/go-avatar/internal/domain"
	"github.com/voidrunr/go-avatar/internal/resilience"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
)

type Storage struct {
	client         *minio.Client
	listObjects    func(context.Context, string, minio.ListObjectsOptions) <-chan minio.ObjectInfo
	bucket         string
	publicEndpoint string
	breaker        *resilience.Breaker
}

func New(endpoint, accessKey, secretKey, bucket, region string, useSSL bool, publicEndpoint string) (*Storage, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, fmt.Errorf("parse endpoint: %w", err)
	}
	host := u.Host
	if host == "" {
		host = endpoint
	}
	secure := useSSL || u.Scheme == "https"
	cl, err := minio.New(host, &minio.Options{
		Creds:  credentials.NewStaticV4(accessKey, secretKey, ""),
		Secure: secure,
		Region: region,
	})
	if err != nil {
		return nil, fmt.Errorf("minio client: %w", err)
	}
	return &Storage{
		client:         cl,
		listObjects:    cl.ListObjects,
		bucket:         bucket,
		publicEndpoint: publicEndpoint,
		breaker:        resilience.New(resilience.Config{Name: "s3"}),
	}, nil
}

func (s *Storage) record(ctx context.Context, permit *resilience.Permit, err error) {
	if permit == nil {
		return
	}
	switch {
	case resilience.IsCanceled(ctx, err):
		permit.Cancel()
	case err == nil || errors.Is(err, domain.ErrNotFound):
		permit.Success()
	default:
		permit.Failure()
	}
}

func (s *Storage) EnsureBucket(ctx context.Context) (retErr error) {
	permit, err := s.breaker.Allow()
	if err != nil {
		return err
	}
	defer func() { s.record(ctx, permit, retErr) }()
	exists, err := s.client.BucketExists(ctx, s.bucket)
	if err != nil {
		return fmt.Errorf("bucket exists: %w", err)
	}
	if exists {
		return nil
	}
	if err := s.client.MakeBucket(ctx, s.bucket, minio.MakeBucketOptions{}); err != nil {
		return fmt.Errorf("make bucket: %w", err)
	}
	return nil
}

func (s *Storage) Put(ctx context.Context, key string, contentType string, data []byte) (retErr error) {
	permit, err := s.breaker.Allow()
	if err != nil {
		return err
	}
	defer func() { s.record(ctx, permit, retErr) }()
	ctx, span := otel.Tracer("go-avatar/storage/s3").Start(ctx, "s3.put_object")
	defer span.End()
	span.SetAttributes(attribute.String("s3.bucket", s.bucket), attribute.String("s3.key", key), attribute.Int("s3.bytes", len(data)))
	_, err = s.client.PutObject(ctx, s.bucket, key, bytes.NewReader(data), int64(len(data)), minio.PutObjectOptions{ContentType: contentType})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return fmt.Errorf("put object: %w", err)
	}
	return nil
}

func (s *Storage) Get(ctx context.Context, key string) (_ []byte, _ string, retErr error) {
	permit, err := s.breaker.Allow()
	if err != nil {
		return nil, "", err
	}
	defer func() { s.record(ctx, permit, retErr) }()
	ctx, span := otel.Tracer("go-avatar/storage/s3").Start(ctx, "s3.get_object")
	defer span.End()
	span.SetAttributes(attribute.String("s3.bucket", s.bucket), attribute.String("s3.key", key))
	fail := func(err error) ([]byte, string, error) {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, "", err
	}
	obj, err := s.client.GetObject(ctx, s.bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return fail(fmt.Errorf("get object: %w", err))
	}
	defer func() { _ = obj.Close() }()
	info, err := obj.Stat()
	if err != nil {
		if minio.ToErrorResponse(err).Code == "NoSuchKey" {
			span.SetAttributes(attribute.Bool("s3.not_found", true))
			return nil, "", domain.ErrNotFound
		}
		return fail(fmt.Errorf("stat object: %w", err))
	}
	b, err := io.ReadAll(obj)
	if err != nil {
		return fail(fmt.Errorf("read object: %w", err))
	}
	span.SetAttributes(attribute.Int("s3.bytes", len(b)))
	ct := info.ContentType
	return b, ct, nil
}

func (s *Storage) Delete(ctx context.Context, key string) (retErr error) {
	permit, err := s.breaker.Allow()
	if err != nil {
		return err
	}
	defer func() { s.record(ctx, permit, retErr) }()
	ctx, span := otel.Tracer("go-avatar/storage/s3").Start(ctx, "s3.remove_object")
	defer span.End()
	span.SetAttributes(attribute.String("s3.bucket", s.bucket), attribute.String("s3.key", key))
	err = s.client.RemoveObject(ctx, s.bucket, key, minio.RemoveObjectOptions{})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return fmt.Errorf("remove object: %w", err)
	}
	return nil
}

func (s *Storage) PresignGet(ctx context.Context, key string, ttl time.Duration) (string, error) {
	u, err := s.client.PresignedGetObject(ctx, s.bucket, key, ttl, nil)
	if err != nil {
		return "", fmt.Errorf("presign: %w", err)
	}
	return u.String(), nil
}

func (s *Storage) Usage(ctx context.Context) (_ int64, retErr error) {
	permit, err := s.breaker.Allow()
	if err != nil {
		return 0, err
	}
	defer func() { s.record(ctx, permit, retErr) }()
	ctx, span := otel.Tracer("go-avatar/storage/s3").Start(ctx, "s3.bucket_usage")
	defer span.End()
	if s.listObjects == nil {
		return 0, errors.New("storage list objects is not configured")
	}
	listCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	total, err := sumObjectSizes(s.listObjects(listCtx, s.bucket, minio.ListObjectsOptions{Recursive: true}))
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return 0, err
	}
	span.SetAttributes(attribute.Int64("s3.bytes", total))
	return total, nil
}

func sumObjectSizes(objects <-chan minio.ObjectInfo) (int64, error) {
	var total int64
	for obj := range objects {
		if obj.Err != nil {
			return 0, fmt.Errorf("list objects: %w", obj.Err)
		}
		total += obj.Size
	}
	return total, nil
}

func (s *Storage) Health(ctx context.Context) (retErr error) {
	permit, err := s.breaker.Allow()
	if err != nil {
		return err
	}
	defer func() { s.record(ctx, permit, retErr) }()
	ctx, span := otel.Tracer("go-avatar/storage/s3").Start(ctx, "s3.health")
	defer span.End()
	exists, err := s.client.BucketExists(ctx, s.bucket)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return fmt.Errorf("bucket exists: %w", err)
	}
	if !exists {
		err := fmt.Errorf("bucket %q not found", s.bucket)
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return err
	}
	return nil
}
