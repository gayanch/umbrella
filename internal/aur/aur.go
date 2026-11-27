// Package aur implements a minimal client for the AUR RPC v5 interface
// (docs/architecture.md: internal/aur). The AUR RPC is the only remote
// umbrella talks to besides the user's own analysis endpoints — no telemetry,
// no update pings (docs/security.md).
//
// Two calls are needed for v0.1:
//
//	Info:   /rpc/?v=5&type=info&arg[]=name...      full metadata + dependencies
//	Search: /rpc/?v=5&type=search&arg=query&by=...  name/description matches
package aur

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// DefaultBaseURL is the official AUR endpoint.
const DefaultBaseURL = "https://aur.archlinux.org"

// RPCVersion is the interface version umbrella speaks.
const RPCVersion = 5

// Package is one result of an info or search call. Fields that the RPC may
// omit or null out (Description, URL, Maintainer, OutOfDate) keep their raw
// JSON shape: pointers, where nil means "not there" — maintainer nil means
// the package is orphaned. Dependency arrays are only populated by Info;
// search results leave them empty.
type Package struct {
	ID             uint64  `json:"ID"`
	Name           string  `json:"Name"`
	PackageBaseID  uint64  `json:"PackageBaseID"`
	PackageBase    string  `json:"PackageBase"`
	Version        string  `json:"Version"`
	Description    *string `json:"Description"`
	URL            *string `json:"URL"`
	Votes          int     `json:"NumVotes"`
	Popularity     float64 `json:"Popularity"`
	OutOfDate      *int64  `json:"OutOfDate"`
	Maintainer     *string `json:"Maintainer"`
	FirstSubmitted int64   `json:"FirstSubmitted"`
	LastModified   int64   `json:"LastModified"`
	URLPath        string  `json:"URLPath"`

	// Dependencies and relations — Info only.
	Depends      []string `json:"Depends"`
	MakeDepends  []string `json:"MakeDepends"`
	CheckDepends []string `json:"CheckDepends"`
	OptDepends   []string `json:"OptDepends"`
	Provides     []string `json:"Provides"`
	Conflicts    []string `json:"Conflicts"`
	Replaces     []string `json:"Replaces"`
	Groups       []string `json:"Groups"`
	License      []string `json:"License"`
	Keywords     []string `json:"Keywords"`
}

// Orphaned reports whether the package has no maintainer.
func (p Package) Orphaned() bool { return p.Maintainer == nil }

// OutOfDateUnix reports whether the package is flagged out-of-date and, if
// so, when the flag was set (unix seconds).
func (p Package) OutOfDateUnix() (int64, bool) {
	if p.OutOfDate == nil || *p.OutOfDate == 0 {
		return 0, false
	}
	return *p.OutOfDate, true
}

// SortKey is the search ordering the CLI exposes (docs/cli.md --sort).
type SortKey string

const (
	SortVotes      SortKey = "votes"
	SortName       SortKey = "name"
	SortPopularity SortKey = "popularity"
)

// Sort orders packages in place: name ascending; votes and popularity
// descending, ties broken by name ascending.
func Sort(packages []Package, key SortKey) {
	lessName := func(i, j int) bool { return packages[i].Name < packages[j].Name }
	switch key {
	case SortName:
		sliceSort(packages, lessName)
	case SortVotes:
		sliceSort(packages, func(i, j int) bool {
			if packages[i].Votes != packages[j].Votes {
				return packages[i].Votes > packages[j].Votes
			}
			return lessName(i, j)
		})
	case SortPopularity:
		sliceSort(packages, func(i, j int) bool {
			if packages[i].Popularity != packages[j].Popularity {
				return packages[i].Popularity > packages[j].Popularity
			}
			return lessName(i, j)
		})
	}
}

func sliceSort(packages []Package, less func(i, j int) bool) {
	sort.Slice(packages, func(i, j int) bool { return less(i, j) })
}

// SearchBy values accepted by the RPC (docs/cli.md: umbrella search).
const (
	ByName       = "name"
	ByNameDesc   = "name-desc"
	ByMaintainer = "maintainer"
)

// Client is an AUR RPC v5 client. It is safe for concurrent use.
type Client struct {
	// base is the endpoint root, without trailing slash.
	base string
	// http does all requests; replaceable for tests and timeouts.
	http *http.Client
	// MaxInfoArgs is the chunk size for Info calls; the RPC accepts at
	// most 250 arg[] parameters per request. Exposed for tests.
	MaxInfoArgs int
}

// NewClient returns a client for baseURL ("" means DefaultBaseURL).
func NewClient(baseURL string) *Client {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	return &Client{
		base:        strings.TrimSuffix(baseURL, "/"),
		http:        &http.Client{Timeout: 30 * time.Second},
		MaxInfoArgs: 250,
	}
}

// response is the common RPC v5 envelope.
type response struct {
	Version     int       `json:"version"`
	Type        string    `json:"type"`
	ResultCount int       `json:"resultcount"`
	Results     []Package `json:"results"`
}

// Info resolves package names to full metadata. It chunks names into
// requests of MaxInfoArgs and concatenates the results; order across chunks
// follows the input, within a chunk the RPC decides. Names the AUR does not
// know are simply absent from the result.
func (c *Client) Info(ctx context.Context, names []string) ([]Package, error) {
	var out []Package
	for start := 0; start < len(names); start += c.MaxInfoArgs {
		end := min(start+c.MaxInfoArgs, len(names))
		q := url.Values{}
		q.Set("v", fmt.Sprint(RPCVersion))
		q.Set("type", "info")
		for _, name := range names[start:end] {
			q.Add("arg[]", name)
		}
		results, err := c.call(ctx, q, "multiinfo")
		if err != nil {
			return nil, err
		}
		out = append(out, results...)
	}
	return out, nil
}

// Search queries the AUR. by selects the match fields: ByName, ByNameDesc
// (default) or ByMaintainer; anything else is rejected before the network.
// Results are in RPC order; use Sort for user-visible ordering.
func (c *Client) Search(ctx context.Context, query, by string) ([]Package, error) {
	query = strings.TrimSpace(query)
	if len(query) < 2 {
		return nil, fmt.Errorf("search query %q too short (the AUR requires at least 2 characters)", query)
	}
	switch by {
	case "", ByName, ByNameDesc, ByMaintainer:
	default:
		return nil, fmt.Errorf("invalid search --by %q (want name, name-desc or maintainer)", by)
	}
	if by == "" {
		by = ByNameDesc
	}
	q := url.Values{}
	q.Set("v", fmt.Sprint(RPCVersion))
	q.Set("type", "search")
	q.Set("by", by)
	q.Set("arg", query)
	return c.call(ctx, q, "search")
}

// Lookup resolves names to metadata keyed by name; names the AUR does not
// know are absent from the map. It is the shape internal/deps consumes.
func (c *Client) Lookup(ctx context.Context, names []string) (map[string]Package, error) {
	results, err := c.Info(ctx, names)
	if err != nil {
		return nil, err
	}
	byName := make(map[string]Package, len(results))
	for _, p := range results {
		byName[p.Name] = p
	}
	return byName, nil
}

// call performs one RPC request and validates the envelope.
func (c *Client) call(ctx context.Context, params url.Values, wantType string) ([]Package, error) {
	endpoint := c.base + "/rpc/?" + params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("aur: build request: %w", err)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("aur: %s: %w", c.base, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return nil, fmt.Errorf("aur: %s: HTTP %d: %s", endpoint, resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var r response
	dec := json.NewDecoder(resp.Body)
	if err := dec.Decode(&r); err != nil {
		return nil, fmt.Errorf("aur: %s: decode response: %w", endpoint, err)
	}
	if r.Type == "error" {
		return nil, fmt.Errorf("aur: %s: the RPC rejected the request", endpoint)
	}
	if r.Version != RPCVersion {
		return nil, fmt.Errorf("aur: %s: unexpected RPC version %d, want %d", endpoint, r.Version, RPCVersion)
	}
	if r.Type != wantType {
		return nil, fmt.Errorf("aur: %s: unexpected response type %q, want %q", endpoint, r.Type, wantType)
	}
	return r.Results, nil
}
