package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

func TestNeedsIndexNow(t *testing.T) {
	cases := []struct {
		p    *PageTrack
		want bool
	}{
		{&PageTrack{}, true}, // never sent
		{&PageTrack{Submitted: "2026-11-20", LastMod: "2026-11-19T00:00:00Z"}, false},    // unchanged since send
		{&PageTrack{Submitted: "2026-11-20", LastMod: "2026-11-24T15:00:00.000Z"}, true}, // changed after send
		{&PageTrack{Submitted: "2026-11-20"}, false},                                     // no lastmod: do not resend
		{&PageTrack{Removed: "2026-11-21"}, false},
		{nil, false},
	}
	for i, c := range cases {
		if got := needsIndexNow(c.p); got != c.want {
			t.Errorf("case %d: got %v want %v", i, got, c.want)
		}
	}
}

func TestIndexNowSubmitSendsToNaverToo(t *testing.T) {
	var mu sync.Mutex
	got := map[string]int{}
	naverStatus := 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Host    string   `json:"host"`
			Key     string   `json:"key"`
			URLList []string `json:"urlList"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		got[r.URL.Path] += len(body.URLList)
		mu.Unlock()
		if body.Host != "example.com" || body.Key != "k123" {
			w.WriteHeader(400)
			return
		}
		if r.URL.Path == "/naver" {
			w.WriteHeader(naverStatus)
			return
		}
		w.WriteHeader(202)
	}))
	defer srv.Close()
	oldA, oldN := indexNowEndpoint, indexNowNaverEndpoint
	indexNowEndpoint, indexNowNaverEndpoint = srv.URL+"/shared", srv.URL+"/naver"
	defer func() { indexNowEndpoint, indexNowNaverEndpoint = oldA, oldN }()

	s := Site{ID: "ex", URL: "https://example.com/"}
	urls := []string{"https://example.com/a/", "https://example.com/b/"}
	if nErr, err := indexNowSubmit(context.Background(), s, "k123", urls); err != nil || nErr != nil {
		t.Fatal(nErr, err)
	}
	if got["/shared"] != 2 || got["/naver"] != 2 {
		t.Fatalf("sent %v, want 2 URLs to each endpoint", got)
	}
	naverStatus = 500 // one endpoint down: still counts as sent
	nErr, err := indexNowSubmit(context.Background(), s, "k123", urls)
	if err != nil {
		t.Fatalf("one failing endpoint should not fail the send: %v", err)
	}
	if nErr == nil {
		t.Fatal("Naver's failure must be reported")
	}
	if _, err := indexNowSubmit(context.Background(), s, "wrong", urls); err == nil {
		t.Fatal("both endpoints rejected the key: want an error")
	}
}

// Pages sent before Naver was contacted directly stay pending for Naver until it accepts them.
func TestRecordNaver(t *testing.T) {
	ps := &PageStore{Pages: map[string]*PageTrack{
		"a": {Submitted: "2026-11-20", LastMod: "2026-11-19"},
		"b": {Removed: "2026-11-21"},
	}}
	if needsIndexNow(ps.Pages["a"]) || !needsNaver(ps.Pages["a"]) || needsNaver(ps.Pages["b"]) {
		t.Fatal("an older page should be pending for Naver only; a removed one never")
	}
	ps.recordNaver([]string{"a"}, errors.New("HTTP 500"))
	if ps.NaverLast.OK || ps.NaverLast.Error == "" || !needsNaver(ps.Pages["a"]) {
		t.Fatal("a failed send must be shown and the page must stay pending")
	}
	ps.recordNaver([]string{"a", "gone"}, nil)
	if !ps.NaverLast.OK || ps.NaverLast.Count != 2 || needsNaver(ps.Pages["a"]) {
		t.Fatal("an accepted page must no longer be pending")
	}
}
