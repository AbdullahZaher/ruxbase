package apis

import (
	"io"
	"net/http"
	"strings"

	"github.com/AbdullahZaher/ruxbase/core"
)

// RealtimeJournalHorizons exports realtimeJournalHorizons for the tests.
var RealtimeJournalHorizons = realtimeJournalHorizons

// RealtimeWarnStalled exports realtimeWarnStalled for the tests.
var RealtimeWarnStalled = realtimeWarnStalled

// FindOrCreateInstallerSuperuser exports findOrCreateInstallerSuperuser for the tests.
var FindOrCreateInstallerSuperuser = findOrCreateInstallerSuperuser

// RegisterOAuth2AvatarFixtureForTest registers an exact-URL in-memory HTTP response
// for safeFileFromURL during tests without affecting any other URLs or safeHTTPClient.
func RegisterOAuth2AvatarFixtureForTest(rawURL string, contentType string, body string) func() {
	oauth2AvatarFixturesMu.Lock()
	oauth2AvatarFixtures[rawURL] = func() (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{contentType}},
			Body:       io.NopCloser(strings.NewReader(body)),
		}, nil
	}
	oauth2AvatarFixturesMu.Unlock()

	return func() {
		oauth2AvatarFixturesMu.Lock()
		delete(oauth2AvatarFixtures, rawURL)
		oauth2AvatarFixturesMu.Unlock()
	}
}

// FrontierStats exposes the release loop counters to the local performance diagnostic.
func FrontierStats(app core.App) map[string]int64 {
	if f := realtimeFrontierFor(app); f != nil {
		return f.stats.snapshot()
	}
	return nil
}

// RealtimeCurrentEndPosition exports the newest retained journal position below the
// release horizon (the read that bounds the release loop) for the tests. It runs the
// same statement without starting the release loop.
func RealtimeCurrentEndPosition(app core.App) (RealtimeJournalPosition, error) {
	_, pos, err := (&realtimeFrontier{app: app}).currentEndPosition()
	return pos, err
}
