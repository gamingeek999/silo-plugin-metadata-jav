// Command silo-plugin-metadata-jav is a Silo metadata plugin that identifies
// JAV files by the product code in their name.
//
// It is built twice. Silo accepts a title without a TMDB, TVDB or IMDb ID only
// when two providers agree on it, and it does not tell a plugin which of its
// providers it is asking, so the second provider has to be its own plugin.
package main

import (
	_ "embed"
	"time"

	"github.com/Silo-Server/silo-plugin-sdk/pkg/pluginsdk/runtime"
)

// Set at build time via -ldflags "-X main.version=... -X main.variant=...".
var (
	version string
	variant string // "" is JAV Metadata, "javbus" is JAV Metadata - JavBus
)

//go:embed manifest.json
var manifestMain []byte

//go:embed manifest_javbus.json
var manifestJavBus []byte

func main() {
	manifest, srv := configured(variant, defaultLookup(variant))
	runtime.ServeManifestWithOptions(manifest, version, runtime.CapabilityServers{MetadataProvider: srv})
}

func configured(variant string, lookup *Lookup) ([]byte, *server) {
	if variant == "javbus" {
		return manifestJavBus, &server{id: "javbus", sites: []string{"javbus", "fc2"}, lookup: lookup}
	}
	return manifestMain, &server{id: "jav", sites: []string{"avbase", "jav321", "fc2"}, lookup: lookup}
}

// defaultLookup gives each plugin only the sites it needs, so that JavBus,
// which limits visitors, is asked once per title. The JavBus plugin also reads
// AVBase: both then report the same release year, which Silo compares.
func defaultLookup(variant string) *Lookup {
	av := avbase{newSite("https://www.avbase.net", 700*time.Millisecond)}
	shop := fc2{newSite("https://adult.contents.fc2.com", 2*time.Second)}
	if variant == "javbus" {
		return NewLookup(av, shop, javbus{newSite("https://www.javbus.com", 2*time.Second)})
	}
	return NewLookup(av, shop, jav321{newSite("https://www.jav321.com", 700*time.Millisecond)})
}
