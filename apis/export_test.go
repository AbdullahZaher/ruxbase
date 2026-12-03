package apis

import "net/http"

// FindOrCreateInstallerSuperuser exports findOrCreateInstallerSuperuser for the tests.
var FindOrCreateInstallerSuperuser = findOrCreateInstallerSuperuser

// SetOAuth2SafeHTTPClientFactoryForTest overrides the HTTP client factory used by
// safeFileFromURL during tests and returns a restore function.
func SetOAuth2SafeHTTPClientFactoryForTest(fn func() *http.Client) func() {
	oauth2HTTPClientMu.Lock()
	prev := oauth2HTTPClientFactory
	if fn != nil {
		oauth2HTTPClientFactory = fn
	} else {
		oauth2HTTPClientFactory = safeHTTPClient
	}
	oauth2HTTPClientMu.Unlock()

	return func() {
		oauth2HTTPClientMu.Lock()
		oauth2HTTPClientFactory = prev
		oauth2HTTPClientMu.Unlock()
	}
}
