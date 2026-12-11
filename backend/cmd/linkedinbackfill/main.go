// linkedinbackfill syncs contacts from LinkedIn via the HarvestAPI REST API
// (https://api.harvest-api.com, X-API-KEY header). For each contact with a
// canonical profile URL it fetches the profile, then creates/updates
// employment_history rows (deduped on organization+title+start_date, with the
// single-snapshot-entry updated in place when LinkedIn shows a new current
// role), fills a missing email, and downloads the profile photo to S3 when
// the contact has none. Dry-run by default; set APPLY=1 to write.
//
// Env: DATABASE_URL (Postgres DSN), HARVEST_API_KEY, S3_BUCKET_NAME (APPLY only).
// Flags: -limit (max contacts), -refresh (include already-enriched contacts),
// -find-email (ask HarvestAPI to resolve an email, extra cost per call),
// -ids "1,2,3" (only these contacts), -search "Name" (print profile-search
// candidates for a name and exit; used to re-resolve dead slugs).
package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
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

type haDate struct {
	Month string `json:"month"`
	Year  int    `json:"year"`
}

func (d *haDate) String() string {
	if d == nil || d.Year == 0 {
		return ""
	}
	if d.Month == "" {
		return fmt.Sprintf("%04d", d.Year)
	}
	return fmt.Sprintf("%04d-%02d", d.Year, monthNum(d.Month))
}

func monthNum(m string) int {
	for i, name := range []string{"Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"} {
		if strings.EqualFold(m, name) {
			return i + 1
		}
	}
	return 0
}

type haExperience struct {
	CompanyName    string  `json:"companyName"`
	Position       string  `json:"position"`
	Location       string  `json:"location"`
	Description    string  `json:"description"`
	StartDate      *haDate `json:"startDate"`
	EndDate        *haDate `json:"endDate"`
	EmploymentType *string `json:"employmentType"`
}

type haProfile struct {
	FirstName   string          `json:"firstName"`
	LastName    string          `json:"lastName"`
	Headline    string          `json:"headline"`
	LinkedInURL string          `json:"linkedinUrl"`
	Photo       json.RawMessage `json:"photo"`
	Emails      []string        `json:"emails"`
	Experience  []haExperience  `json:"experience"`
}

func (p *haProfile) photoURL() string {
	if len(p.Photo) == 0 || string(p.Photo) == "null" {
		return ""
	}
	var s string
	if err := json.Unmarshal(p.Photo, &s); err == nil {
		return s
	}
	var obj struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(p.Photo, &obj); err == nil {
		return obj.URL
	}
	return ""
}

type haResponse struct {
	Element *haProfile `json:"element"`
	Status  int        `json:"status"`
	Cost    float64    `json:"cost"`
}

func fetchProfile(ctx context.Context, hc *http.Client, apiKey, slug string, findEmail bool) (*haProfile, float64, error) {
	q := url.Values{"publicIdentifier": {slug}}
	if findEmail {
		q.Set("findEmail", "true")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.harvest-api.com/linkedin/profile?"+q.Encode(), nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("X-API-KEY", apiKey)
	resp, err := hc.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("harvestapi status %d: %s", resp.StatusCode, strings.TrimSpace(string(body))[:min(200, len(body))])
	}
	var out haResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, 0, err
	}
	if out.Element == nil {
		return nil, out.Cost, fmt.Errorf("harvestapi returned no profile (status %d)", out.Status)
	}
	return out.Element, out.Cost, nil
}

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
		x0 += (w - h) / 2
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

var slugRe = regexp.MustCompile(`linkedin\.com/in/([^/?#]+)`)

func norm(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), " ") }

type entry struct {
	Org, Title, Role, Start, End, Notes string
}

func truncRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

func desiredEntries(p *haProfile) []entry {
	var out []entry
	for _, e := range p.Experience {
		org := strings.TrimSpace(e.CompanyName)
		title := strings.TrimSpace(e.Position)
		if org == "" && title == "" {
			continue
		}
		role := ""
		if e.EmploymentType != nil {
			role = strings.TrimSpace(*e.EmploymentType)
		}
		notes := strings.TrimSpace(e.Description)
		if loc := strings.TrimSpace(e.Location); loc != "" {
			if notes != "" {
				notes = loc + "\n" + notes
			} else {
				notes = loc
			}
		}
		out = append(out, entry{Org: org, Title: title, Role: role, Start: e.StartDate.String(), End: e.EndDate.String(), Notes: truncRunes(notes, 950)})
	}
	return out
}

type existingEntry struct {
	ID    int64
	Org   string
	Title string
	Role  string
	Dept  string
	Start string
	End   string
	Notes string
}

func searchProfiles(ctx context.Context, hc *http.Client, apiKey, name string) error {
	q := url.Values{"search": {name}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.harvest-api.com/linkedin/profile-search?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-API-KEY", apiKey)
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("harvestapi status %d: %s", resp.StatusCode, strings.TrimSpace(string(body))[:min(200, len(body))])
	}
	var out struct {
		Elements []struct {
			PublicIdentifier string `json:"publicIdentifier"`
			FirstName        string `json:"firstName"`
			LastName         string `json:"lastName"`
			Headline         string `json:"headline"`
			Location         struct {
				LinkedInText string `json:"linkedinText"`
			} `json:"location"`
		} `json:"elements"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return err
	}
	for _, e := range out.Elements {
		fmt.Printf("%s | %s %s | %s | %s\n", e.PublicIdentifier, e.FirstName, e.LastName, e.Headline, e.Location.LinkedInText)
	}
	return nil
}

func main() {
	ctx := context.Background()
	apply := os.Getenv("APPLY") == "1"
	apiKey := os.Getenv("HARVEST_API_KEY")
	limit := flag.Int("limit", 25, "max contacts to process")
	refresh := flag.Bool("refresh", false, "include contacts that already have >1 employment entries")
	findEmail := flag.Bool("find-email", false, "ask HarvestAPI to resolve emails (extra cost)")
	idsFlag := flag.String("ids", "", "comma-separated contact ids (overrides selection)")
	search := flag.String("search", "", "print profile-search candidates for this name and exit")
	flag.Parse()

	hc := &http.Client{Timeout: 120 * time.Second}
	if *search != "" {
		if apiKey == "" {
			log.Fatal("HARVEST_API_KEY not set")
		}
		if err := searchProfiles(ctx, hc, apiKey, *search); err != nil {
			log.Fatal(err)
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

	var idFilter map[int64]bool
	if *idsFlag != "" {
		idFilter = map[int64]bool{}
		for _, part := range strings.Split(*idsFlag, ",") {
			var n int64
			if _, err := fmt.Sscan(strings.TrimSpace(part), &n); err == nil {
				idFilter[n] = true
			}
		}
	}

	query := "SELECT c.id, c.user_id, c.firstname, c.lastname, COALESCE(c.email,''), COALESCE(c.photo,''), COALESCE(c.organization,''), COALESCE(c.job_title,''), c.urls, " +
		"(SELECT count(*) FROM employment_histories e WHERE e.contact_id = c.id) FROM contacts c " +
		"WHERE c.deleted_at IS NULL AND c.urls ILIKE '%linkedin.com/in/%' ORDER BY c.id"
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		log.Fatalf("query: %v", err)
	}
	type cand struct {
		id       int64
		userID   int64
		name     string
		email    string
		photo    string
		org      string
		title    string
		slug     string
		empCount int
	}
	var cands []cand
	for rows.Next() {
		var c cand
		var first, last, urlsJSON string
		if err := rows.Scan(&c.id, &c.userID, &first, &last, &c.email, &c.photo, &c.org, &c.title, &urlsJSON, &c.empCount); err != nil {
			log.Fatal(err)
		}
		c.name = strings.TrimSpace(first + " " + last)
		var urls []struct {
			Value string `json:"value"`
		}
		if err := json.Unmarshal([]byte(urlsJSON), &urls); err != nil {
			continue
		}
		slug := ""
		for _, u := range urls {
			if m := slugRe.FindStringSubmatch(u.Value); m != nil {
				slug = m[1]
				break
			}
		}
		if slug == "" {
			continue
		}
		c.slug = slug
		if idFilter != nil {
			if !idFilter[c.id] {
				continue
			}
		} else if c.empCount > 1 && !*refresh {
			continue
		}
		cands = append(cands, c)
	}
	rows.Close()
	if len(cands) > *limit {
		cands = cands[:*limit]
	}
	fmt.Printf("contacts to sync: %d (apply=%v)\n", len(cands), apply)

	var s3c *s3.Client
	bucket := os.Getenv("S3_BUCKET_NAME")
	if apply && bucket == "" {
		log.Fatal("S3_BUCKET_NAME not set (required with APPLY=1)")
	}
	if apply {
		s3c, err = s3Client(ctx)
		if err != nil {
			log.Fatalf("s3 client: %v", err)
		}
	}

	var totalCost float64
	counts := map[string]int{}
	for _, c := range cands {
		profile, cost, err := fetchProfile(ctx, hc, apiKey, c.slug, *findEmail)
		totalCost += cost
		if err != nil {
			fmt.Printf("contact %d (%s): fetch failed: %v\n", c.id, c.name, err)
			counts["fetch_failed"]++
			continue
		}
		counts[syncContact(ctx, db, s3c, bucket, apply, c.id, c.userID, c.email, c.photo, c.org, c.title, profile)]++
		time.Sleep(300 * time.Millisecond)
	}
	fmt.Printf("done: %v totalCost=%g (apply=%v)\n", counts, totalCost, apply)
}

func syncContact(ctx context.Context, db *sql.DB, s3c *s3.Client, bucket string, apply bool, id, userID int64, email, photo, curOrg, curTitle string, profile *haProfile) string {
	desired := desiredEntries(profile)
	if len(desired) == 0 {
		fmt.Printf("contact %d: no experience entries\n", id)
		return "no_entries"
	}
	rows, err := db.QueryContext(ctx, "SELECT id, COALESCE(organization,''), COALESCE(job_title,''), COALESCE(role,''), COALESCE(department,''), COALESCE(start_date,''), COALESCE(end_date,''), COALESCE(notes,'') FROM employment_histories WHERE contact_id = $1 AND deleted_at IS NULL ORDER BY id", id)
	if err != nil {
		fmt.Printf("contact %d: existing query: %v\n", id, err)
		return "error"
	}
	var existing []existingEntry
	for rows.Next() {
		var e existingEntry
		if err := rows.Scan(&e.ID, &e.Org, &e.Title, &e.Role, &e.Dept, &e.Start, &e.End, &e.Notes); err != nil {
			rows.Close()
			fmt.Printf("contact %d: scan existing: %v\n", id, err)
			return "error"
		}
		existing = append(existing, e)
	}
	rows.Close()

	used := map[int64]bool{}
	var pending []entry
	updates := 0
	for _, e := range desired {
		matched := int64(0)
		isExact := false
		for _, x := range existing {
			if used[x.ID] {
				continue
			}
			if norm(x.Org) == norm(e.Org) && norm(x.Title) == norm(e.Title) && x.Start == e.Start {
				matched = x.ID
				isExact = true
				break
			}
		}
		if matched == 0 {
			for _, x := range existing {
				if !used[x.ID] && norm(x.Org) == norm(e.Org) && norm(x.Title) == norm(e.Title) {
					matched = x.ID
					break
				}
			}
		}
		if matched != 0 {
			used[matched] = true
			if isExact {
				continue
			}
			updates++
			fmt.Printf("contact %d: update entry %d -> %s / %s (%s..%s)\n", id, matched, e.Org, e.Title, e.Start, e.End)
			if apply {
				if _, err := db.ExecContext(ctx, "UPDATE employment_histories SET organization=$1, job_title=$2, role=$3, start_date=$4, end_date=$5, notes=$6, updated_at=NOW() WHERE id=$7 AND user_id=$8", e.Org, e.Title, e.Role, e.Start, e.End, e.Notes, matched, userID); err != nil {
					fmt.Printf("contact %d: update failed: %v\n", id, err)
					return "error"
				}
			}
			continue
		}
		pending = append(pending, e)
	}

	var unused []existingEntry
	for _, x := range existing {
		if !used[x.ID] {
			unused = append(unused, x)
		}
	}
	var presents []entry
	for _, e := range pending {
		if e.End == "" {
			presents = append(presents, e)
		}
	}
	if len(unused) == 1 && len(presents) == 1 {
		e := presents[0]
		fmt.Printf("contact %d: update-current entry %d -> %s / %s\n", id, unused[0].ID, e.Org, e.Title)
		if apply {
			if _, err := db.ExecContext(ctx, "UPDATE employment_histories SET organization=$1, job_title=$2, role=$3, start_date=$4, end_date=$5, notes=$6, updated_at=NOW() WHERE id=$7 AND user_id=$8", e.Org, e.Title, e.Role, e.Start, e.End, e.Notes, unused[0].ID, userID); err != nil {
				fmt.Printf("contact %d: update-current failed: %v\n", id, err)
				return "error"
			}
		}
		updates++
		for i, pe := range pending {
			if pe.Org == e.Org && pe.Title == e.Title && pe.Start == e.Start {
				pending = append(pending[:i], pending[i+1:]...)
				break
			}
		}
	}

	created := 0
	for _, e := range pending {
		fmt.Printf("contact %d: create %s / %s (%s..%s)\n", id, e.Org, e.Title, e.Start, e.End)
		if apply {
			if _, err := db.ExecContext(ctx, "INSERT INTO employment_histories (created_at, updated_at, user_id, contact_id, organization, department, job_title, role, start_date, end_date, notes) VALUES (NOW(), NOW(), $1, $2, $3, '', $4, $5, $6, $7, $8)", userID, id, e.Org, e.Title, e.Role, e.Start, e.End, e.Notes); err != nil {
				fmt.Printf("contact %d: insert failed: %v\n", id, err)
				return "error"
			}
		}
		created++
	}

	// Refresh scalar current role from the present-tense entry, else latest start.
	current := entry{}
	for _, e := range desired {
		if e.End == "" {
			current = e
			break
		}
	}
	// No present-tense entry: leave scalars alone (a dateless current entry may exist).
	if current.Org != "" && (current.Org != curOrg || current.Title != curTitle) {
		fmt.Printf("contact %d: scalars -> %s / %s\n", id, current.Org, current.Title)
		if apply {
			if _, err := db.ExecContext(ctx, "UPDATE contacts SET organization=$1, job_title=$2, updated_at=NOW() WHERE id=$3", current.Org, current.Title, id); err != nil {
				fmt.Printf("contact %d: scalar update failed: %v\n", id, err)
				return "error"
			}
		}
	}

	if email == "" {
		for _, em := range profile.Emails {
			em = strings.TrimSpace(em)
			if strings.Contains(em, "@") {
				fmt.Printf("contact %d: email -> %s\n", id, em)
				if apply {
					if _, err := db.ExecContext(ctx, "UPDATE contacts SET email=$1, updated_at=NOW() WHERE id=$2", em, id); err != nil {
						fmt.Printf("contact %d: email update failed: %v\n", id, err)
					}
				}
				break
			}
		}
	}

	if photo == "" {
		if pu := profile.photoURL(); pu != "" {
			fmt.Printf("contact %d: photo available %s\n", id, pu[:min(90, len(pu))])
			if apply {
				if err := storePhoto(ctx, db, s3c, bucket, id, pu); err != nil {
					fmt.Printf("contact %d: photo store failed: %v\n", id, err)
				}
			}
		}
	}
	_ = updates
	_ = created
	return "synced"
}

func storePhoto(ctx context.Context, db *sql.DB, s3c *s3.Client, bucket string, contactID int64, photoURL string) error {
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
