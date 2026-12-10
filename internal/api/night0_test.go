package api

import (
	"net/http/httptest"
	"os"
	"testing"

	"github.com/Mashrafi-Elahi/night-watch/internal/replay"
)

// TestNight0 replays the official practice night. Needs GEMINI_API_KEY
// (or a warm cache) for the rule texts; skipped without it.
func TestNight0(t *testing.T) {
	if os.Getenv("GEMINI_API_KEY") == "" {
		t.Skip("no GEMINI_API_KEY")
	}
	srv := httptest.NewServer(NewHandler())
	defer srv.Close()
	rep, err := replay.Run(srv.URL, "../../spec/Night_Watch_Night_0.json", "-t")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range rep.Diffs {
		t.Error(d)
	}
	if rep.Passed != rep.Total {
		t.Fatalf("%d/%d", rep.Passed, rep.Total)
	}
}
