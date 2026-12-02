package configuration

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Mavergreen/fleet/internal/ghapi"
)

func TestDiscoveryIncludesExpectedPrivateRepository(t *testing.T) {
	direct := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("discovery attempted mutation")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/orgs/o/repos":
			if r.URL.Query().Get("type") != "all" {
				t.Error("private enumeration excluded")
			}
			fmt.Fprint(w, `[{"id":1,"full_name":"o/public"},{"id":3,"full_name":"o/new"}]`)
		case "/repos/o/private":
			direct++
			fmt.Fprint(w, `{"id":2,"full_name":"o/private","private":true}`)
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	result, err := Discover(context.Background(), ghapi.New("fixture", ghapi.Options{BaseURL: server.URL}), "o", []ExpectedRepository{{Repository: "o/public", ID: 1}, {Repository: "o/private", ID: 2}})
	if err != nil || !result.Complete || len(result.Repositories) != 3 || direct != 1 {
		t.Fatalf("private expectation omitted: %+v %v", result, err)
	}
	found := false
	for _, r := range result.Repositories {
		if r.Repository == "o/private" {
			found = r.Registered && r.Private && r.ID == 2 && r.Status == Observed
		}
	}
	if !found {
		t.Fatal("registered private identity not preserved")
	}
}

func TestDiscoveryCannotReadIsNotMissingOrClean(t *testing.T) {
	for _, status := range []int{403, 404, 500} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/orgs/o/repos" {
					fmt.Fprint(w, `[]`)
					return
				}
				w.WriteHeader(status)
				fmt.Fprint(w, `{"message":"unavailable"}`)
			}))
			defer server.Close()
			result, err := Discover(context.Background(), ghapi.New("fixture", ghapi.Options{BaseURL: server.URL, Sleep: func(time.Duration) {}}), "o", []ExpectedRepository{{Repository: "o/private", ID: 2}})
			if err != nil || result.Complete || len(result.Repositories) != 1 || result.Repositories[0].Status == Missing || result.Repositories[0].Status == Observed {
				t.Fatalf("unreadable repository treated as absent/clean: %+v %v", result, err)
			}
		})
	}
}

func TestDiscoveryRefusesRecreatedIdentityAndIncompletePagination(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/orgs/o/repos" {
			if r.URL.Query().Get("page") == "2" {
				w.WriteHeader(500)
				return
			}
			w.Header().Set("Link", fmt.Sprintf(`<http://%s/orgs/o/repos?page=2>; rel="next"`, r.Host))
			fmt.Fprint(w, `[{"id":1,"full_name":"o/public"}]`)
			return
		}
		fmt.Fprint(w, `{"id":999,"full_name":"o/private","private":true}`)
	}))
	defer server.Close()
	result, err := Discover(context.Background(), ghapi.New("fixture", ghapi.Options{BaseURL: server.URL, Sleep: func(time.Duration) {}}), "o", []ExpectedRepository{{Repository: "o/private", ID: 2}})
	if err != nil || result.Complete || len(result.Issues) == 0 {
		t.Fatalf("partial enumeration passed: %+v %v", result, err)
	}
	for _, r := range result.Repositories {
		if r.Repository == "o/private" && r.Status == Observed {
			t.Fatal("recreated repository satisfied registered ID")
		}
	}
}

func TestDiscoveryRejectsDuplicateRegisteredIDsBeforeReading(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; fmt.Fprint(w, `[]`) }))
	defer server.Close()
	result, err := Discover(context.Background(), ghapi.New("fixture", ghapi.Options{BaseURL: server.URL}), "o", []ExpectedRepository{{Repository: "o/one", ID: 2}, {Repository: "o/two", ID: 2}})
	if err == nil || result.Complete || calls != 0 {
		t.Fatalf("ambiguous registration read as valid: %+v %v calls=%d", result, err, calls)
	}
}

func TestDiscoveryCannotCertifyTwoNamesForOneObservedID(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/orgs/o/repos" {
			fmt.Fprint(w, `[{"id":2,"full_name":"o/old-name"}]`)
			return
		}
		fmt.Fprint(w, `{"id":2,"full_name":"o/private","private":true}`)
	}))
	defer server.Close()
	result, err := Discover(context.Background(), ghapi.New("fixture", ghapi.Options{BaseURL: server.URL}), "o", []ExpectedRepository{{Repository: "o/private", ID: 2}})
	if err != nil || result.Complete {
		t.Fatalf("inconsistent identity set certified: %+v %v", result, err)
	}
}
