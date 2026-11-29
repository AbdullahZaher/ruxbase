// Package upstream exposes the embedded PocketBase synchronization manifest.
package upstream

import (
	_ "embed"
	"sync"

	"github.com/AbdullahZaher/ruxbase/internal/version"
)

//go:embed pocketbase.json
var manifestData []byte

var parseManifest = sync.OnceValues(func() (version.Manifest, error) {
	return version.ParseManifest(manifestData)
})

// Manifest returns the version identity shared by the server and the importer.
func Manifest() (version.Manifest, error) {
	return parseManifest()
}
