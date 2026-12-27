// Command catalog writes index.json, the plugin catalog Silo reads, from the
// manifests and the binaries in dist/.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log"
	"os"
)

const repo = "https://github.com/gamingeek999/silo-plugin-metadata-jav"

type binary struct {
	URL      string `json:"url"`
	Checksum string `json:"checksum"`
}

type entry struct {
	Manifest map[string]any    `json:"manifest"`
	RepoURL  string            `json:"repo_url"`
	Binaries map[string]binary `json:"binaries"`
	Tag      string            `json:"tag"`
}

func main() {
	var plugins []entry
	for _, p := range []struct{ manifest, file string }{
		{"manifest.json", "silo-plugin-metadata-jav"},
		{"manifest_javbus.json", "silo-plugin-metadata-jav-javbus"},
	} {
		raw, err := os.ReadFile(p.manifest)
		check(err)
		e := entry{RepoURL: repo, Binaries: map[string]binary{}}
		check(json.Unmarshal(raw, &e.Manifest))
		delete(e.Manifest, "checksum") // differs per binary
		e.Tag = "v" + e.Manifest["version"].(string)
		if len(plugins) > 0 && plugins[0].Tag != e.Tag {
			log.Fatal("the manifests have different versions")
		}
		for _, arch := range []string{"amd64", "arm64"} {
			name := p.file + "-linux-" + arch
			data, err := os.ReadFile("dist/" + name)
			check(err)
			sum := sha256.Sum256(data)
			e.Binaries["linux/"+arch] = binary{repo + "/releases/download/" + e.Tag + "/" + name, hex.EncodeToString(sum[:])}
		}
		plugins = append(plugins, e)
	}
	out, err := json.MarshalIndent(map[string]any{"plugins": plugins}, "", "  ")
	check(err)
	check(os.WriteFile("index.json", append(out, '\n'), 0o644))
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
