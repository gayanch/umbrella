package aur

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// newFakeServer returns a server serving handler plus the client pointed at it.
func newFakeServer(t *testing.T, handler http.HandlerFunc) (*httptest.Server, *Client) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c := NewClient(srv.URL)
	return srv, c
}

// fakePackage builds a minimal info-result body for one name.
func fakePackage(name string) map[string]any {
	return map[string]any{
		"ID":          123,
		"Name":        name,
		"PackageBase": name,
		"Version":     "1.0-1",
		"NumVotes":    5,
	}
}

func envelope(list []map[string]any) string {
	return fmt.Sprintf(`{"version":5,"type":"multiinfo","resultcount":%d,"results":%s}`,
		len(list), mustJSON(list))
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func TestInfoSingle(t *testing.T) {
	_, c := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		var q url.Values = r.URL.Query()
		if got := q["arg[]"]; len(got) != 1 || got[0] != "yt-dlp" {
			t.Errorf("arg[] = %v", got)
		}
		fmt.Fprint(w, envelope([]map[string]any{fakePackage("yt-dlp")}))
	})

	results, err := c.Info(context.Background(), []string{"yt-dlp"})
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if len(results) != 1 || results[0].Name != "yt-dlp" {
		t.Errorf("results = %+v", results)
	}
	if results[0].Votes != 5 {
		t.Errorf("Votes = %d, want 5", results[0].Votes)
	}
}

func TestInfoChunksRequests(t *testing.T) {
	var requests int
	_, c := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		requests++
		var names []map[string]any
		for _, arg := range r.URL.Query()["arg[]"] {
			names = append(names, fakePackage(arg))
		}
		fmt.Fprint(w, envelope(names))
	})
	c.MaxInfoArgs = 2

	names := []string{"a", "b", "c", "d", "e"}
	results, err := c.Info(context.Background(), names)
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if requests != 3 { // 2 + 2 + 1
		t.Errorf("made %d requests, want 3", requests)
	}
	if len(results) != len(names) {
		t.Errorf("got %d results, want %d", len(results), len(names))
	}
}

func TestInfoEmptyResult(t *testing.T) {
	_, c := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"version":5,"type":"multiinfo","resultcount":0,"results":[]}`)
	})
	results, err := c.Info(context.Background(), []string{"ghost"})
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if len(results) != 0 {
		t.Errorf("results = %+v, want empty", results)
	}
}

func TestInfoJSONQuirks(t *testing.T) {
	// The RPC nulls Description/URL/Maintainer for orphans and OutOfDate for
	// up-to-date packages; the reverse for maintained/outdated ones.
	_, c := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"version":5,"type":"multiinfo","resultcount":2,"results":[
			{"ID":1,"Name":"orphan","PackageBase":"orphan","Version":"1-1",
			 "Description":null,"URL":null,"NumVotes":0,"Popularity":0,
			 "OutOfDate":null,"Maintainer":null},
			{"ID":2,"Name":"kept","PackageBase":"kept","Version":"2-1",
			 "Description":"kept desc","URL":"https://example.org","NumVotes":3,
			 "Popularity":1.5,"OutOfDate":1700000000,"Maintainer":"someone"}
		]}`)
	})
	results, err := c.Info(context.Background(), []string{"orphan", "kept"})
	if err != nil {
		t.Fatalf("Info: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("results = %+v", results)
	}

	orphan := results[0]
	if !orphan.Orphaned() {
		t.Error("orphan.Orphaned() = false")
	}
	if _, outdated := orphan.OutOfDateUnix(); outdated {
		t.Error("orphan should not be out-of-date")
	}

	kept := results[1]
	if kept.Orphaned() {
		t.Error("kept.Orphaned() = true")
	}
	if ts, ok := kept.OutOfDateUnix(); !ok || ts != 1700000000 {
		t.Errorf("OutOfDateUnix = %d, %v", ts, ok)
	}
}

func TestInfoErrorEnvelope(t *testing.T) {
	_, c := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"version":5,"type":"error","resultcount":0,"results":[]}`)
	})
	if _, err := c.Info(context.Background(), []string{"a"}); err == nil {
		t.Fatal("Info succeeded, want error envelope rejection")
	}
}

func TestInfoWrongVersion(t *testing.T) {
	_, c := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"version":6,"type":"multiinfo","resultcount":0,"results":[]}`)
	})
	if _, err := c.Info(context.Background(), []string{"a"}); err == nil {
		t.Fatal("Info succeeded, want version mismatch error")
	}
}

func TestInfoUnexpectedType(t *testing.T) {
	_, c := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"version":5,"type":"search","resultcount":0,"results":[]}`)
	})
	if _, err := c.Info(context.Background(), []string{"a"}); err == nil {
		t.Fatal("Info succeeded, want unexpected-type error")
	}
}

func TestInfoNon200(t *testing.T) {
	_, c := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		fmt.Fprint(w, "upstream exploded")
	})
	_, err := c.Info(context.Background(), []string{"a"})
	if err == nil || !strings.Contains(err.Error(), "502") {
		t.Errorf("err = %v, want HTTP 502 mentioned", err)
	}
}

func TestInfoBrokenJSON(t *testing.T) {
	_, c := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "<html>not json</html>")
	})
	if _, err := c.Info(context.Background(), []string{"a"}); err == nil {
		t.Fatal("Info succeeded, want decode error")
	}
}

func TestInfoRespectsContext(t *testing.T) {
	_, c := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		// never respond; the context must cancel the request
		<-r.Context().Done()
	})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Info(ctx, []string{"a"}); err == nil {
		t.Fatal("Info succeeded with a cancelled context")
	}
}

func TestSearchBuildsQuery(t *testing.T) {
	var gotQuery url.Values
	_, c := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		fmt.Fprint(w, `{"version":5,"type":"search","resultcount":0,"results":[]}`)
	})

	if _, err := c.Search(context.Background(), "ytdl", ByName); err != nil {
		t.Fatalf("Search: %v", err)
	}
	if gotQuery.Get("type") != "search" {
		t.Errorf("type = %q", gotQuery.Get("type"))
	}
	if gotQuery.Get("by") != ByName {
		t.Errorf("by = %q, want name", gotQuery.Get("by"))
	}
	if gotQuery.Get("arg") != "ytdl" {
		t.Errorf("arg = %q", gotQuery.Get("arg"))
	}

	// empty by defaults to name-desc
	if _, err := c.Search(context.Background(), "ytdl", ""); err != nil {
		t.Fatalf("Search: %v", err)
	}
	if gotQuery.Get("by") != ByNameDesc {
		t.Errorf("by = %q, want name-desc", gotQuery.Get("by"))
	}
}

func TestSearchValidation(t *testing.T) {
	_, c := newFakeServer(t, func(w http.ResponseWriter, r *http.Request) {
		t.Error("no request should reach the server")
	})
	if _, err := c.Search(context.Background(), "y", ""); err == nil {
		t.Error("short query accepted")
	}
	if _, err := c.Search(context.Background(), "ok", "votes"); err == nil {
		t.Error("invalid by accepted")
	}
}

func TestSort(t *testing.T) {
	mk := func(name string, votes int, pop float64) Package {
		return Package{Name: name, Votes: votes, Popularity: pop}
	}
	packages := []Package{
		mk("b", 5, 1.0), mk("a", 5, 2.0), mk("c", 9, 0.5), mk("a", 1, 3.0),
	}

	Sort(packages, SortVotes)
	for i, want := range []string{"c", "a", "b", "a"} {
		if packages[i].Name != want {
			t.Errorf("votes: position %d = %q, want %q", i, packages[i].Name, want)
		}
	}

	packages = []Package{mk("b", 1, 1), mk("a", 0, 9), mk("c", 0, 2)}
	Sort(packages, SortPopularity)
	for i, want := range []string{"a", "c", "b"} {
		if packages[i].Name != want {
			t.Errorf("popularity: position %d = %q, want %q", i, packages[i].Name, want)
		}
	}

	packages = []Package{mk("c", 0, 0), mk("a", 9, 0), mk("b", 0, 0)}
	Sort(packages, SortName)
	for i, want := range []string{"a", "b", "c"} {
		if packages[i].Name != want {
			t.Errorf("name: position %d = %q, want %q", i, packages[i].Name, want)
		}
	}
}
