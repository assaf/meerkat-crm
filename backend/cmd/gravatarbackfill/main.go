package main

// gravatarbackfill fills missing contact photos from Gravatar by email
// address. Dry-run by default; set APPLY=1 to write to S3 and the database.

import (
	"bytes"
	"context"
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/google/uuid"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/nfnt/resize"
)

func s3Client(ctx context.Context) (*s3.Client, error) {
	region := os.Getenv("AWS_REGION")
	if region == "" {
		region = "us-east-1"
	}
	var creds aws.CredentialsProvider
	if roleArn := os.Getenv("AWS_ROLE_ARN"); roleArn != "" {
		token := os.Getenv("VERCEL_OIDC_TOKEN")
		if token == "" {
			return nil, fmt.Errorf("VERCEL_OIDC_TOKEN missing")
		}
		stsClient := sts.New(sts.Options{Region: region})
		out, err := stsClient.AssumeRoleWithWebIdentity(ctx, &sts.AssumeRoleWithWebIdentityInput{
			RoleArn:          &roleArn,
			RoleSessionName:  aws.String("meerkat-gravatar-backfill"),
			WebIdentityToken: &token,
		})
		if err != nil {
			return nil, err
		}
		c := out.Credentials
		creds = credentials.NewStaticCredentialsProvider(*c.AccessKeyId, *c.SecretAccessKey, *c.SessionToken)
	} else {
		creds = credentials.NewStaticCredentialsProvider(os.Getenv("AWS_ACCESS_KEY_ID"), os.Getenv("AWS_SECRET_ACCESS_KEY"), "")
	}
	return s3.New(s3.Options{Region: region, Credentials: creds}), nil
}

func cropSquare(img image.Image) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w == h {
		return img
	}
	size := w
	x0, y0 := b.Min.X, b.Min.Y
	if h < w {
		size = h
		x0 += (w - h) / 2
	} else {
		y0 += (h - w) / 2
	}
	type subImager interface {
		SubImage(image.Rectangle) image.Image
	}
	si, ok := img.(subImager)
	if !ok {
		return img
	}
	return si.SubImage(image.Rect(x0, y0, x0+size, y0+size))
}

func encodeJPEG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 85})
	return buf.Bytes(), err
}

func main() {
	ctx := context.Background()
	apply := os.Getenv("APPLY") == "1"
	bucket := os.Getenv("S3_BUCKET_NAME")
	db, err := sql.Open("pgx", os.Getenv("DATABASE_URL"))
	if err != nil {
		log.Fatalf("db open: %v", err)
	}
	defer db.Close()

	rows, err := db.Query(`SELECT id, email FROM contacts
		WHERE deleted_at IS NULL AND (photo IS NULL OR photo = '') AND email IS NOT NULL AND email <> ''`)
	if err != nil {
		log.Fatalf("query: %v", err)
	}
	type cand struct {
		id    int64
		email string
	}
	var cands []cand
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.id, &c.email); err != nil {
			log.Fatal(err)
		}
		cands = append(cands, c)
	}
	rows.Close()
	fmt.Printf("contacts without photo: %d\n", len(cands))

	hc := &http.Client{Timeout: 20 * time.Second}
	var client *s3.Client
	if apply {
		client, err = s3Client(ctx)
		if err != nil {
			log.Fatalf("s3 client: %v", err)
		}
	}
	filled, missed := 0, 0
	for _, c := range cands {
		email := strings.ToLower(strings.TrimSpace(c.email))
		sum := md5.Sum([]byte(email))
		url := "https://www.gravatar.com/avatar/" + hex.EncodeToString(sum[:]) + "?s=800&d=404"
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		req.Header.Set("User-Agent", "MeerkatCRM/1.0 gravatar-backfill")
		resp, err := hc.Do(req)
		if err != nil || resp.StatusCode != 200 {
			missed++
			continue
		}
		data, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			missed++
			continue
		}
		img, _, err := image.Decode(bytes.NewReader(data))
		if err != nil {
			missed++
			continue
		}
		filled++
		if !apply {
			fmt.Printf("would fill: %s (contact %d)\n", c.email, c.id)
			continue
		}
		img = cropSquare(img)
		photoImg := img
		if img.Bounds().Dx() > 400 || img.Bounds().Dy() > 400 {
			photoImg = resize.Resize(400, 400, img, resize.Lanczos3)
		}
		photoData, err := encodeJPEG(photoImg)
		if err != nil {
			log.Printf("encode contact %d: %v", c.id, err)
			continue
		}
		thumbData, err := encodeJPEG(resize.Resize(48, 48, img, resize.Lanczos3))
		if err != nil {
			log.Printf("thumb contact %d: %v", c.id, err)
			continue
		}
		base := uuid.New().String()
		photoKey := base + "_photo.jpg"
		thumbKey := base + "_thumb.jpg"
		if _, err := client.PutObject(ctx, &s3.PutObjectInput{Bucket: &bucket, Key: &photoKey, Body: bytes.NewReader(photoData), ContentType: aws.String("image/jpeg")}); err != nil {
			log.Printf("s3 put photo contact %d: %v", c.id, err)
			continue
		}
		if _, err := client.PutObject(ctx, &s3.PutObjectInput{Bucket: &bucket, Key: &thumbKey, Body: bytes.NewReader(thumbData), ContentType: aws.String("image/jpeg")}); err != nil {
			log.Printf("s3 put thumb contact %d: %v", c.id, err)
			continue
		}
		if _, err := db.ExecContext(ctx, "UPDATE contacts SET photo = $1, photo_thumbnail_file = $2, photo_thumbnail = '', updated_at = NOW() WHERE id = $3", photoKey, thumbKey, c.id); err != nil {
			log.Printf("db update contact %d: %v", c.id, err)
			continue
		}
	}
	fmt.Printf("done: %d with gravatar, %d without (apply=%v)\n", filled, missed, apply)
}
