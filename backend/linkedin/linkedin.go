// Package linkedin syncs CRM contacts from LinkedIn via the HarvestAPI REST
// API (https://api.harvest-api.com, X-API-KEY header). It is used by the
// linkedinbackfill command (manual/backfill runs, photos included) and by the
// scheduled daily job in services (new contacts only, see LinkedinSyncedAt).
package linkedin

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// ErrProfileNotFound marks a slug HarvestAPI could not resolve (dead profile).
// Callers stamp such contacts as attempted so the daily job does not retry
// them forever; transient errors are not wrapped in it and get retried.
var ErrProfileNotFound = errors.New("linkedin profile not found")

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
	FirstName        string          `json:"firstName"`
	PublicIdentifier string          `json:"publicIdentifier"`
	LastName         string          `json:"lastName"`
	Headline         string          `json:"headline"`
	LinkedInURL      string          `json:"linkedinUrl"`
	Photo            json.RawMessage `json:"photo"`
	Emails           []string        `json:"emails"`
	Experience       []haExperience  `json:"experience"`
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
		return nil, out.Cost, fmt.Errorf("%w: %s (status %d)", ErrProfileNotFound, slug, out.Status)
	}
	return out.Element, out.Cost, nil
}

// fetchProfileByEmail resolves a profile from a work email (best-effort live
// search by HarvestAPI). An empty element (no confident match) is reported as
// ErrProfileNotFound with the call cost still returned.
func fetchProfileByEmail(ctx context.Context, hc *http.Client, apiKey string, c candidate) (*haProfile, float64, error) {
	q := url.Values{"email": {c.email}}
	if c.first != "" {
		q.Set("firstName", c.first)
	}
	if c.last != "" {
		q.Set("lastName", c.last)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.harvest-api.com/linkedin/profile-by-email?"+q.Encode(), nil)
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
	if out.Element == nil || out.Element.FirstName == "" {
		return nil, out.Cost, fmt.Errorf("%w: email %s", ErrProfileNotFound, c.email)
	}
	return out.Element, out.Cost, nil
}

func profileNameMatches(p *haProfile, c candidate) bool {
	return norm(p.FirstName+" "+p.LastName) == norm(c.first+" "+c.last)
}

// resolveCandidate finds a LinkedIn profile for a contact without a stored
// profile URL: by email first (name-verified), else by name search with a
// company/headline corroboration. A found profile's slug is persisted by
// the caller so later syncs go direct.
func resolveCandidate(ctx context.Context, hc *http.Client, opts Options, c candidate) (*haProfile, float64, error) {
	if c.email != "" {
		p, cost, err := fetchProfileByEmail(ctx, hc, opts.APIKey, c)
		if err != nil {
			return nil, cost, err
		}
		if !profileNameMatches(p, c) {
			return nil, cost, fmt.Errorf("%w: email match %q does not match %q", ErrProfileNotFound, p.FirstName+" "+p.LastName, c.name)
		}
		return p, cost, nil
	}
	results, err := SearchProfiles(ctx, hc, opts.APIKey, c.name)
	if err != nil {
		return nil, 0, err
	}
	var slug string
	if len(results) == 1 {
		slug = results[0].PublicIdentifier
	} else {
		for _, r := range results {
			if c.org != "" && strings.Contains(norm(r.Headline), norm(c.org)) {
				slug = r.PublicIdentifier
				break
			}
		}
	}
	if slug == "" {
		return nil, 0, fmt.Errorf("%w: name search for %q", ErrProfileNotFound, c.name)
	}
	p, cost, err := fetchProfile(ctx, hc, opts.APIKey, slug, false)
	if err != nil {
		return nil, cost, err
	}
	if !profileNameMatches(p, c) {
		return nil, cost, fmt.Errorf("%w: search match %q does not match %q", ErrProfileNotFound, p.FirstName+" "+p.LastName, c.name)
	}
	return p, cost, nil
}

// SearchResult is one profile-search candidate (used to re-resolve dead slugs;
// matches must be reviewed by a human before any URL is updated).
type SearchResult struct {
	PublicIdentifier string
	Headline         string
	Location         string
}

func SearchProfiles(ctx context.Context, hc *http.Client, apiKey, name string) ([]SearchResult, error) {
	q := url.Values{"search": {name}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.harvest-api.com/linkedin/profile-search?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-API-KEY", apiKey)
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("harvestapi status %d: %s", resp.StatusCode, strings.TrimSpace(string(body))[:min(200, len(body))])
	}
	var out struct {
		Elements []struct {
			PublicIdentifier string `json:"publicIdentifier"`
			Headline         string `json:"headline"`
			Location         struct {
				LinkedInText string `json:"linkedinText"`
			} `json:"location"`
		} `json:"elements"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	results := make([]SearchResult, 0, len(out.Elements))
	for _, e := range out.Elements {
		results = append(results, SearchResult{PublicIdentifier: e.PublicIdentifier, Headline: e.Headline, Location: e.Location.LinkedInText})
	}
	return results, nil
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
		if org == "" && (role == "Freelance" || role == "Self-employed") {
			org = role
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
	// Collapse duplicates the API sometimes emits for one role (e.g. a stale
	// cached "CTO" alongside "Co-Founder & CTO" for the same Intalio stint):
	// same org + dates keeps the fuller title.
	seen := map[string]int{}
	deduped := out[:0]
	for _, e := range out {
		key := norm(e.Org) + "|" + e.Start + "|" + e.End
		if i, ok := seen[key]; ok {
			if len(e.Title) > len(deduped[i].Title) {
				deduped[i] = e
			}
			continue
		}
		seen[key] = len(deduped)
		deduped = append(deduped, e)
	}
	out = deduped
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

// Options controls a SyncContacts run.
type Options struct {
	APIKey         string
	Limit          int            // max contacts; <=0 means no limit
	Refresh        bool           // include already-synced contacts (default: only linkedin_synced_at IS NULL)
	IDs            map[int64]bool // if set, only these contacts (overrides Refresh)
	FindEmail      bool
	FindWindowDays int  // days back to consider URL-less contacts for find-mode (default 7)
	Apply          bool // false = dry-run plan only
	// PhotoFunc stores a fetched profile photo for a contact. Nil skips photos
	// (the scheduled job passes nil; the backfill command passes an S3 store).
	PhotoFunc func(ctx context.Context, contactID int64, photoURL string) error
}

// Summary reports per-run outcome counts and the HarvestAPI cost consumed.
type Summary struct {
	Counts map[string]int
	Cost   float64
}

type candidate struct {
	id       int64
	userID   int64
	name     string
	first    string
	last     string
	urlsJSON string
	email    string
	photo    string
	org      string
	title    string
	slug     string
	empCount int
}

// SyncContacts fetches LinkedIn profiles for the selected contacts and syncs
// employment history (create/update deduped), missing email, missing photo
// (when PhotoFunc is set) and current-role scalars. In Apply mode every
// attempted contact is stamped linkedin_synced_at (found, not-found, and
// no-experience outcomes); transient fetch errors are not stamped so the
// next run retries them.
func SyncContacts(ctx context.Context, db *sql.DB, opts Options) (Summary, error) {
	hc := &http.Client{Timeout: 120 * time.Second}
	cands, err := selectCandidates(ctx, db, opts)
	if err != nil {
		return Summary{}, err
	}
	sum := Summary{Counts: map[string]int{}}
	for _, c := range cands {
		if ctx.Err() != nil {
			break
		}
		var profile *haProfile
		var cost float64
		var ferr error
		if c.slug != "" {
			profile, cost, ferr = fetchProfile(ctx, hc, opts.APIKey, c.slug, opts.FindEmail)
		} else {
			profile, cost, ferr = resolveCandidate(ctx, hc, opts, c)
			if ferr == nil && profile.PublicIdentifier != "" {
				if opts.Apply {
					persistLinkedInURL(ctx, db, c, profile.PublicIdentifier)
				} else {
					fmt.Printf("contact %d (%s): would link linkedin.com/in/%s\n", c.id, c.name, profile.PublicIdentifier)
				}
			}
		}
		sum.Cost += cost
		if ferr != nil {
			if errors.Is(ferr, ErrProfileNotFound) {
				sum.Counts["not_found"]++
				if opts.Apply {
					stampSynced(ctx, db, c.id)
				}
			} else {
				sum.Counts["fetch_failed"]++
				fmt.Printf("contact %d (%s): fetch failed: %v\n", c.id, c.name, ferr)
			}
			continue
		}
		outcome := syncOne(ctx, db, opts, c, profile)
		sum.Counts[outcome]++
		if opts.Apply && outcome != "error" {
			stampSynced(ctx, db, c.id)
		}
		time.Sleep(300 * time.Millisecond)
	}
	return sum, nil
}

func stampSynced(ctx context.Context, db *sql.DB, contactID int64) {
	// No updated_at bump: stamping alone must not churn CardDAV ETags.
	if _, err := db.ExecContext(ctx, "UPDATE contacts SET linkedin_synced_at = NOW() WHERE id = $1", contactID); err != nil {
		fmt.Printf("contact %d: stamp failed: %v\n", contactID, err)
	}
}

// persistLinkedInURL stores a resolved canonical profile URL on the contact
// so later syncs fetch it directly instead of resolving again.
func persistLinkedInURL(ctx context.Context, db *sql.DB, c candidate, slug string) {
	var arr []map[string]any
	if strings.TrimSpace(c.urlsJSON) != "" && c.urlsJSON != "null" {
		if err := json.Unmarshal([]byte(c.urlsJSON), &arr); err != nil {
			fmt.Printf("contact %d: urls parse failed: %v\n", c.id, err)
			return
		}
	}
	newURL := "https://www.linkedin.com/in/" + slug
	for _, u := range arr {
		if v, _ := u["value"].(string); strings.EqualFold(v, newURL) {
			return
		}
	}
	arr = append(arr, map[string]any{"type": "LinkedIn", "value": newURL})
	encoded, err := json.Marshal(arr)
	if err != nil {
		fmt.Printf("contact %d: urls encode failed: %v\n", c.id, err)
		return
	}
	if _, err := db.ExecContext(ctx, "UPDATE contacts SET urls=$1, updated_at=NOW() WHERE id=$2", string(encoded), c.id); err != nil {
		fmt.Printf("contact %d: persist linkedin url failed: %v\n", c.id, err)
	}
}

// isPostgresDB reports whether db is backed by pgx (vs the SQLite driver),
// whose placeholder style differs ($1.. vs ?). The database package's
// dialect global is not set on every path (e.g. this package used from the
// backfill command), so inspect the driver directly.
func isPostgresDB(db *sql.DB) bool {
	t := fmt.Sprintf("%T", db.Driver())
	return strings.Contains(t, "stdlib") || strings.Contains(t, "pgx")
}

func selectCandidates(ctx context.Context, db *sql.DB, opts Options) ([]candidate, error) {
	query := "SELECT c.id, c.user_id, c.firstname, c.lastname, COALESCE(c.email,''), COALESCE(c.photo,''), COALESCE(c.organization,''), COALESCE(c.job_title,''), COALESCE(c.urls,'[]'), " +
		"(SELECT count(*) FROM employment_histories e WHERE e.contact_id = c.id) FROM contacts c " +
		"WHERE c.deleted_at IS NULL"
	// database/sql placeholders differ by driver: pgx wants $1.. and SQLite ?.
	p1, p2 := "?", "?"
	if isPostgresDB(db) {
		p1, p2 = "$1", "$2"
	}
	var args []any
	if opts.IDs == nil && !opts.Refresh {
		// New-contacts mode: unstamped contacts with a profile URL, plus
		// recently created URL-less contacts resolved by email/search.
		days := opts.FindWindowDays
		if days <= 0 {
			days = 7
		}
		cutoff := time.Now().UTC().Add(-time.Duration(days) * 24 * time.Hour)
		query += " AND c.linkedin_synced_at IS NULL AND (c.urls LIKE " + p1 + " OR c.created_at > " + p2 + ")"
		args = append(args, "%linkedin.com/in/%", cutoff)
	} else if opts.IDs == nil {
		query += " AND c.urls LIKE " + p1
		args = append(args, "%linkedin.com/in/%")
	}
	query += " ORDER BY c.id"
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cands []candidate
	for rows.Next() {
		var c candidate
		var first, last, urlsJSON string
		if err := rows.Scan(&c.id, &c.userID, &first, &last, &c.email, &c.photo, &c.org, &c.title, &urlsJSON, &c.empCount); err != nil {
			return nil, err
		}
		c.name = strings.TrimSpace(first + " " + last)
		c.first = first
		c.last = last
		c.urlsJSON = urlsJSON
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
		if slug == "" && opts.Refresh && opts.IDs == nil {
			continue
		}
		c.slug = slug
		if opts.IDs != nil {
			if !opts.IDs[c.id] {
				continue
			}
		}
		cands = append(cands, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if opts.Limit > 0 && len(cands) > opts.Limit {
		cands = cands[:opts.Limit]
	}
	return cands, nil
}

func syncOne(ctx context.Context, db *sql.DB, opts Options, c candidate, profile *haProfile) string {
	desired := desiredEntries(profile)
	if len(desired) == 0 {
		fmt.Printf("contact %d: no experience entries\n", c.id)
		return "no_entries"
	}
	rows, err := db.QueryContext(ctx, "SELECT id, COALESCE(organization,''), COALESCE(job_title,''), COALESCE(role,''), COALESCE(department,''), COALESCE(start_date,''), COALESCE(end_date,''), COALESCE(notes,'') FROM employment_histories WHERE contact_id = $1 AND deleted_at IS NULL ORDER BY id", c.id)
	if err != nil {
		fmt.Printf("contact %d: existing query: %v\n", c.id, err)
		return "error"
	}
	var existing []existingEntry
	for rows.Next() {
		var e existingEntry
		if err := rows.Scan(&e.ID, &e.Org, &e.Title, &e.Role, &e.Dept, &e.Start, &e.End, &e.Notes); err != nil {
			rows.Close()
			fmt.Printf("contact %d: scan existing: %v\n", c.id, err)
			return "error"
		}
		existing = append(existing, e)
	}
	rows.Close()

	used := map[int64]bool{}
	var pending []entry
	for _, e := range desired {
		matched := int64(0)
		isExact := false
		for _, x := range existing {
			if !used[x.ID] && norm(x.Org) == norm(e.Org) && norm(x.Title) == norm(e.Title) && x.Start == e.Start {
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
			fmt.Printf("contact %d: update entry %d -> %s / %s (%s..%s)\n", c.id, matched, e.Org, e.Title, e.Start, e.End)
			if opts.Apply {
				if _, err := db.ExecContext(ctx, "UPDATE employment_histories SET organization=$1, job_title=$2, role=$3, start_date=$4, end_date=$5, notes=$6, updated_at=NOW() WHERE id=$7 AND user_id=$8", e.Org, e.Title, e.Role, e.Start, e.End, e.Notes, matched, c.userID); err != nil {
					fmt.Printf("contact %d: update failed: %v\n", c.id, err)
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
		fmt.Printf("contact %d: update-current entry %d -> %s / %s\n", c.id, unused[0].ID, e.Org, e.Title)
		if opts.Apply {
			if _, err := db.ExecContext(ctx, "UPDATE employment_histories SET organization=$1, job_title=$2, role=$3, start_date=$4, end_date=$5, notes=$6, updated_at=NOW() WHERE id=$7 AND user_id=$8", e.Org, e.Title, e.Role, e.Start, e.End, e.Notes, unused[0].ID, c.userID); err != nil {
				fmt.Printf("contact %d: update-current failed: %v\n", c.id, err)
				return "error"
			}
		}
		for i, pe := range pending {
			if pe.Org == e.Org && pe.Title == e.Title && pe.Start == e.Start {
				pending = append(pending[:i], pending[i+1:]...)
				break
			}
		}
	}

	for _, e := range pending {
		fmt.Printf("contact %d: create %s / %s (%s..%s)\n", c.id, e.Org, e.Title, e.Start, e.End)
		if opts.Apply {
			if _, err := db.ExecContext(ctx, "INSERT INTO employment_histories (created_at, updated_at, user_id, contact_id, organization, department, job_title, role, start_date, end_date, notes) VALUES (NOW(), NOW(), $1, $2, $3, '', $4, $5, $6, $7, $8)", c.userID, c.id, e.Org, e.Title, e.Role, e.Start, e.End, e.Notes); err != nil {
				fmt.Printf("contact %d: insert failed: %v\n", c.id, err)
				return "error"
			}
		}
	}

	// Refresh scalar current role only from a present-tense entry; with none,
	// leave scalars alone (a dateless current entry may exist).
	for _, e := range desired {
		if e.End != "" {
			continue
		}
		if e.Org != "" && (e.Org != c.org || e.Title != c.title) {
			fmt.Printf("contact %d: scalars -> %s / %s\n", c.id, e.Org, e.Title)
			if opts.Apply {
				if _, err := db.ExecContext(ctx, "UPDATE contacts SET organization=$1, job_title=$2, updated_at=NOW() WHERE id=$3", e.Org, e.Title, c.id); err != nil {
					fmt.Printf("contact %d: scalar update failed: %v\n", c.id, err)
					return "error"
				}
			}
		}
		break
	}

	if c.email == "" {
		for _, em := range profile.Emails {
			em = strings.TrimSpace(em)
			if strings.Contains(em, "@") {
				fmt.Printf("contact %d: email -> %s\n", c.id, em)
				if opts.Apply {
					if _, err := db.ExecContext(ctx, "UPDATE contacts SET email=$1, updated_at=NOW() WHERE id=$2", em, c.id); err != nil {
						fmt.Printf("contact %d: email update failed: %v\n", c.id, err)
					}
				}
				break
			}
		}
	}

	if c.photo == "" && opts.PhotoFunc != nil {
		if pu := profile.photoURL(); pu != "" {
			fmt.Printf("contact %d: photo available %s\n", c.id, pu[:min(90, len(pu))])
			if opts.Apply {
				if err := opts.PhotoFunc(ctx, c.id, pu); err != nil {
					fmt.Printf("contact %d: photo store failed: %v\n", c.id, err)
				}
			}
		}
	}
	return "synced"
}
