// linkedinbackfill syncs contacts from LinkedIn via the HarvestAPI REST API
// (see backend/linkedin). Dry-run by default; set APPLY=1 to write.
//
// Env: DATABASE_URL (Postgres DSN), HARVEST_API_KEY, S3_BUCKET_NAME (APPLY only).
// Flags: -limit (max contacts), -refresh (include already-synced contacts),
// -find-email (ask HarvestAPI to resolve emails, extra cost per call),
// -ids "1,2,3" (only these contacts), -search "Name" (print profile-search
// candidates for a name and exit; used to re-resolve dead slugs).
//
// Default selection is new contacts only: canonical profile URL present and
// linkedin_synced_at IS NULL. Every APPLY attempt (found, not-found, or
// no-experience) stamps linkedin_synced_at; transient failures retry next run.
package main

import (
	"bytes"
	"context"
	"database/sql"
	"flag"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"log"
	"meerkat/linkedin"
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
			RoleSessionName:  aws.String("meerkat-linkedin-backfill"),
			WebIdentityToken: &token,
		})
		if err != nil {
			return nil, fmt.Errorf("vercel oidc failed: %w", err)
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
		x0 += (w - size) / 2
	} else {
		y0 += (h - size) / 2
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

func storePhoto(ctx context.Context, db *sql.DB, s3c *s3.Client, bucket string) func(context.Context, int64, string) error {
	return func(ctx context.Context, contactID int64, photoURL string) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, photoURL, nil)
		if err != nil {
			return err
		}
		req.Header.Set("User-Agent", "MeerkatCRM/1.0 linkedin-backfill")
		hc := &http.Client{Timeout: 30 * time.Second}
		resp, err := hc.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("photo fetch status %d", resp.StatusCode)
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, 10<<20))
		if err != nil {
			return err
		}
		img, _, err := image.Decode(bytes.NewReader(data))
		if err != nil {
			return err
		}
		img = cropSquare(img)
		photoImg := img
		if img.Bounds().Dx() > 400 || img.Bounds().Dy() > 400 {
			photoImg = resize.Resize(400, 400, img, resize.Lanczos3)
		}
		photoData, err := encodeJPEG(photoImg)
		if err != nil {
			return err
		}
		thumbData, err := encodeJPEG(resize.Resize(48, 48, img, resize.Lanczos3))
		if err != nil {
			return err
		}
		base := uuid.New().String()
		photoKey := base + "_photo.jpg"
		thumbKey := base + "_thumb.jpg"
		if _, err := s3c.PutObject(ctx, &s3.PutObjectInput{Bucket: &bucket, Key: &photoKey, Body: bytes.NewReader(photoData), ContentType: aws.String("image/jpeg")}); err != nil {
			return err
		}
		if _, err := s3c.PutObject(ctx, &s3.PutObjectInput{Bucket: &bucket, Key: &thumbKey, Body: bytes.NewReader(thumbData), ContentType: aws.String("image/jpeg")}); err != nil {
			return err
		}
		_, err = db.ExecContext(ctx, "UPDATE contacts SET photo=$1, photo_thumbnail_file=$2, photo_thumbnail='', updated_at=NOW() WHERE id=$3", photoKey, thumbKey, contactID)
		return err
	}
}

func main() {
	ctx := context.Background()
	apply := os.Getenv("APPLY") == "1"
	apiKey := os.Getenv("HARVEST_API_KEY")
	limit := flag.Int("limit", 25, "max contacts to process")
	refresh := flag.Bool("refresh", false, "include already-synced contacts")
	findEmail := flag.Bool("find-email", false, "ask HarvestAPI to resolve emails (extra cost)")
	findWindowDays := flag.Int("find-window-days", 7, "days back to look for URL-less new contacts")
	idsFlag := flag.String("ids", "", "comma-separated contact ids (overrides selection)")
	search := flag.String("search", "", "print profile-search candidates for this name and exit")
	flag.Parse()

	hc := &http.Client{Timeout: 120 * time.Second}
	if *search != "" {
		if apiKey == "" {
			log.Fatal("HARVEST_API_KEY not set")
		}
		results, err := linkedin.SearchProfiles(ctx, hc, apiKey, *search)
		if err != nil {
			log.Fatal(err)
		}
		for _, r := range results {
			fmt.Printf("%s | %s | %s\n", r.PublicIdentifier, r.Headline, r.Location)
		}
		return
	}
	if apiKey == "" {
		log.Fatal("HARVEST_API_KEY not set")
	}

	db, err := sql.Open("pgx", os.Getenv("DATABASE_URL"))
	if err != nil {
		log.Fatalf("db open: %v", err)
	}
	defer db.Close()

	bucket := os.Getenv("S3_BUCKET_NAME")
	var photoFunc func(context.Context, int64, string) error
	if apply {
		if bucket == "" {
			log.Fatal("S3_BUCKET_NAME not set (required with APPLY=1)")
		}
		s3c, err := s3Client(ctx)
		if err != nil {
			log.Fatalf("s3 client: %v", err)
		}
		photoFunc = storePhoto(ctx, db, s3c, bucket)
	}

	var ids map[int64]bool
	if *idsFlag != "" {
		ids = map[int64]bool{}
		for _, part := range strings.Split(*idsFlag, ",") {
			var n int64
			if _, err := fmt.Sscan(strings.TrimSpace(part), &n); err == nil {
				ids[n] = true
			}
		}
	}

	sum, err := linkedin.SyncContacts(ctx, db, linkedin.Options{
		APIKey:         apiKey,
		Limit:          *limit,
		Refresh:        *refresh,
		IDs:            ids,
		FindEmail:      *findEmail,
		FindWindowDays: *findWindowDays,
		Apply:          apply,
		PhotoFunc:      photoFunc,
	})
	if err != nil {
		log.Fatalf("sync: %v", err)
	}
	fmt.Printf("done: %v totalCost=%g (apply=%v)\n", sum.Counts, sum.Cost, apply)
}
