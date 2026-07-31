package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
)

func CatalogHash(manifests []Manifest) string {
	items := append([]Manifest(nil), manifests...)
	sort.Slice(items, func(i, j int) bool {
		if items[i].Name == items[j].Name {
			return items[i].Version < items[j].Version
		}
		return items[i].Name < items[j].Name
	})
	b, _ := json.Marshal(items)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func Allows(manifests []Manifest, name, version string) bool {
	for _, m := range manifests {
		if m.Name == name && m.Version == version {
			return true
		}
	}
	return false
}
