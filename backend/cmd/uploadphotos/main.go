package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sts"
)

// uploadphotos copies a local photo directory into the configured S3 bucket,
// one object per file with the filename as key (matching contact.Photo values).
func main() {
	ctx := context.Background()
	bucket := os.Getenv("S3_BUCKET_NAME")
	dir := os.Getenv("PHOTOS_DIR")
	if bucket == "" || dir == "" {
		log.Fatal("S3_BUCKET_NAME and PHOTOS_DIR are required")
	}
	region := os.Getenv("AWS_REGION")
	if region == "" {
		region = "us-east-1"
	}
	var creds aws.CredentialsProvider
	if roleArn := os.Getenv("AWS_ROLE_ARN"); roleArn != "" {
		token := os.Getenv("VERCEL_OIDC_TOKEN")
		if token == "" {
			log.Fatal("AWS_ROLE_ARN set but VERCEL_OIDC_TOKEN missing (run: vercel env pull)")
		}
		stsClient := sts.New(sts.Options{Region: region})
		out, err := stsClient.AssumeRoleWithWebIdentity(ctx, &sts.AssumeRoleWithWebIdentityInput{
			RoleArn:          &roleArn,
			RoleSessionName:  aws.String("meerkat-photo-upload"),
			WebIdentityToken: &token,
		})
		if err != nil {
			log.Fatalf("assume role: %v", err)
		}
		c := out.Credentials
		creds = credentials.NewStaticCredentialsProvider(*c.AccessKeyId, *c.SecretAccessKey, *c.SessionToken)
		fmt.Println("assumed role; expires", c.Expiration.Format(time.RFC3339))
	} else {
		creds = credentials.NewStaticCredentialsProvider(os.Getenv("AWS_ACCESS_KEY_ID"), os.Getenv("AWS_SECRET_ACCESS_KEY"), "")
	}
	client := s3.New(s3.Options{Region: region, Credentials: creds})

	entries, err := os.ReadDir(dir)
	if err != nil {
		log.Fatal(err)
	}
	uploaded, failed := 0, 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			fmt.Println("read fail", name, err)
			failed++
			continue
		}
		ctype := "image/jpeg"
		if strings.HasSuffix(strings.ToLower(name), ".png") {
			ctype = "image/png"
		}
		_, err = client.PutObject(ctx, &s3.PutObjectInput{
			Bucket: &bucket, Key: &name, Body: strings.NewReader(string(data)), ContentType: &ctype,
		})
		if err != nil {
			fmt.Println("put fail", name, err)
			failed++
			continue
		}
		uploaded++
	}
	fmt.Printf("uploaded %d files, %d failed, bucket %s\n", uploaded, failed, bucket)
}
