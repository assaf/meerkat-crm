package linkedin

import (
	"encoding/json"
	"testing"
)

func TestDesiredEntriesMapping(t *testing.T) {
	et := "Full-time"
	p := &haProfile{Experience: []haExperience{
		{CompanyName: "CaptivateIQ", Position: "Solutions Architect", EmploymentType: &et,
			StartDate: &haDate{Month: "Jul", Year: 2023}, EndDate: &haDate{Month: "Mar", Year: 2024},
			Location: "San Francisco Bay Area", Description: "Built things."},
		{CompanyName: "Yahoo Inc", Position: "Software Engineer",
			StartDate: &haDate{Year: 2000}, EndDate: nil},
	}}
	got := desiredEntries(p)
	if len(got) != 2 {
		t.Fatalf("entries=%d", len(got))
	}
	if got[0].Start != "2023-07" || got[0].End != "2024-03" || got[0].Role != "Full-time" {
		t.Errorf("entry0=%+v", got[0])
	}
	if got[0].Notes != "San Francisco Bay Area\nBuilt things." {
		t.Errorf("notes=%q", got[0].Notes)
	}
	if got[1].Start != "2000" || got[1].End != "" {
		t.Errorf("entry1=%+v", got[1])
	}
}

func TestPhotoURLShapes(t *testing.T) {
	for raw, want := range map[string]string{
		`"https://x/y.jpg"`:         "https://x/y.jpg",
		`{"url":"https://x/z.jpg"}`: "https://x/z.jpg",
		`null`:                      "",
		`{"width":800,"height":800,"url":"https://x/w.jpg"}`: "https://x/w.jpg",
	} {
		p := &haProfile{Photo: json.RawMessage(raw)}
		if got := p.photoURL(); got != want {
			t.Errorf("photoURL(%s)=%q want %q", raw, got, want)
		}
	}
}

func TestDesiredEntriesDedupeAndFreelanceOrg(t *testing.T) {
	fl := "Freelance"
	p := &haProfile{Experience: []haExperience{
		{CompanyName: "Intalio", Position: "CTO", StartDate: &haDate{Month: "Aug", Year: 1999}, EndDate: &haDate{Month: "Jul", Year: 2009}},
		{CompanyName: "Intalio", Position: "Co-Founder & CTO", StartDate: &haDate{Month: "Aug", Year: 1999}, EndDate: &haDate{Month: "Jul", Year: 2009}},
		{Position: "Freelance", EmploymentType: &fl, StartDate: &haDate{Month: "Jan", Year: 2022}, EndDate: &haDate{Month: "Dec", Year: 2023}},
	}}
	got := desiredEntries(p)
	if len(got) != 2 {
		t.Fatalf("entries=%d %+v", len(got), got)
	}
	if got[0].Title != "Co-Founder & CTO" {
		t.Errorf("kept title=%q", got[0].Title)
	}
	if got[1].Org != "Freelance" {
		t.Errorf("freelance org=%q", got[1].Org)
	}
}

func TestProfileNameMatches(t *testing.T) {
	c := candidate{first: "Peter", last: "Zotto", name: "Peter Zotto"}
	if !profileNameMatches(&haProfile{FirstName: "Peter", LastName: "Zotto"}, c) {
		t.Error("exact name should match")
	}
	if profileNameMatches(&haProfile{FirstName: "Peter", LastName: "Smith"}, c) {
		t.Error("different last name must not match")
	}
	if profileNameMatches(&haProfile{}, c) {
		t.Error("empty profile must not match")
	}
}
