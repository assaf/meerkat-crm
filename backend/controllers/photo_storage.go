package controllers

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
)

// Photo storage on Vercel: profile photos live in the provisioned S3 bucket
// instead of local disk. Credentials come from Vercel OIDC federation
// (AWS_ROLE_ARN + VERCEL_OIDC_TOKEN, exchanged via STS AssumeRoleWithWebIdentity)
// when available, falling back to static AWS_ACCESS_KEY_ID/AWS_SECRET_ACCESS_KEY
// for local development. With no bucket configured, photos stay on disk.

var (
	s3Mu        sync.Mutex
	s3Cached    *s3.Client
	s3ExpiresAt time.Time
)

type oidcContextKey string

const oidcTokenKey oidcContextKey = "vercel-oidc-token"

// WithOIDCToken carries the per-request Vercel OIDC token (header
// x-vercel-oidc-token, injected by server middleware) into photo storage.
func WithOIDCToken(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, oidcTokenKey, token)
}

var s3CachedToken string

func photoStorageS3(bucket string) bool { return bucket != "" }

func photoS3Client(ctx context.Context) (*s3.Client, error) {
	region := os.Getenv("AWS_REGION")
	if region == "" {
		region = "us-east-1"
	}
	token := ""
	if v, ok := ctx.Value(oidcTokenKey).(string); ok {
		token = v
	}
	if token == "" {
		token = os.Getenv("VERCEL_OIDC_TOKEN")
	}
	s3Mu.Lock()
	defer s3Mu.Unlock()
	if s3Cached != nil && s3CachedToken == token && time.Now().Add(time.Minute).Before(s3ExpiresAt) {
		return s3Cached, nil
	}
	var creds aws.CredentialsProvider
	s3CachedToken = token
	if roleArn := os.Getenv("AWS_ROLE_ARN"); roleArn != "" {
		if token == "" {
			return nil, fmt.Errorf("AWS_ROLE_ARN is set but no OIDC token (header or env) is available")
		}
		stsClient := sts.New(sts.Options{Region: region})
		out, err := stsClient.AssumeRoleWithWebIdentity(ctx, &sts.AssumeRoleWithWebIdentityInput{
			RoleArn:          &roleArn,
			RoleSessionName:  aws.String("meerkat-photos"),
			WebIdentityToken: &token,
		})
		if err != nil {
			return nil, fmt.Errorf("assume S3 role: %w", err)
		}
		c := out.Credentials
		creds = credentials.NewStaticCredentialsProvider(*c.AccessKeyId, *c.SecretAccessKey, *c.SessionToken)
		s3ExpiresAt = *c.Expiration
	} else {
		creds = credentials.NewStaticCredentialsProvider(os.Getenv("AWS_ACCESS_KEY_ID"), os.Getenv("AWS_SECRET_ACCESS_KEY"), "")
		s3ExpiresAt = time.Now().Add(12 * time.Hour)
	}
	s3Cached = s3.New(s3.Options{Region: region, Credentials: creds})
	return s3Cached, nil
}

func putPhotoObject(ctx context.Context, bucket, key string, data []byte) error {
	client, err := photoS3Client(ctx)
	if err != nil {
		return err
	}
	_, err = client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:      &bucket,
		Key:         &key,
		Body:        bytes.NewReader(data),
		ContentType: aws.String("image/jpeg"),
	})
	return err
}

var errPhotoNotFound = errors.New("photo object not found")

func getPhotoObject(ctx context.Context, bucket, key string) ([]byte, time.Time, error) {
	client, err := photoS3Client(ctx)
	if err != nil {
		return nil, time.Time{}, err
	}
	out, err := client.GetObject(ctx, &s3.GetObjectInput{Bucket: &bucket, Key: &key})
	if err != nil {
		var noSuchKey *types.NoSuchKey
		if errors.As(err, &noSuchKey) {
			return nil, time.Time{}, errPhotoNotFound
		}
		return nil, time.Time{}, err
	}
	defer out.Body.Close()
	data, err := io.ReadAll(out.Body)
	if err != nil {
		return nil, time.Time{}, err
	}
	var mod time.Time
	if out.LastModified != nil {
		mod = *out.LastModified
	}
	return data, mod, nil
}

func deletePhotoObjects(ctx context.Context, bucket string, keys ...string) {
	client, err := photoS3Client(ctx)
	if err != nil {
		return
	}
	for _, key := range keys {
		if key == "" {
			continue
		}
		_, _ = client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &bucket, Key: &key})
	}
}
