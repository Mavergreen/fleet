package ghapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNamedCollectionCannotMistakeAnUnknownEmptyArrayForAbsence(t *testing.T) {
	for _, tc := range []struct {
		body  string
		valid bool
		count int
	}{
		{`{"installations":[]}`, true, 0}, {`{"installations":[{"id":1}]}`, true, 1},
		{`{"errors":[]}`, false, 0}, {`{"repositories":[]}`, false, 0}, {`{"installations":null}`, false, 0}, {`[]`, false, 0},
	} {
		t.Run(tc.body, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, tc.body) }))
			defer s.Close()
			count := 0
			err := GetPagedCollection(context.Background(), New("fixture", Options{BaseURL: s.URL}), "/installations", "installations", func(json.RawMessage) error { count++; return nil })
			if (err == nil) != tc.valid || count != tc.count {
				t.Fatalf("count%d error%v", count, err)
			}
		})
	}
}

func TestNamedCollectionMemoBindsCollectionSchema(t *testing.T) {
	reads := 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads++
		fmt.Fprint(w, `{"installations":[{"id":1}],"repositories":[]}`)
	}))
	defer s.Close()
	c := NewMemo(New("fixture", Options{BaseURL: s.URL}))
	for i := 0; i < 2; i++ {
		n := 0
		if err := GetPagedCollection(context.Background(), c, "/both", "installations", func(json.RawMessage) error { n++; return nil }); err != nil || n != 1 {
			t.Fatalf("%d %v", n, err)
		}
	}
	if err := GetPagedCollection(context.Background(), c, "/both", "repositories", func(json.RawMessage) error { t.Fatal("wrong cached schema"); return nil }); err != nil {
		t.Fatal(err)
	}
	if reads != 2 {
		t.Fatalf("schema-aware reads %d", reads)
	}
}
