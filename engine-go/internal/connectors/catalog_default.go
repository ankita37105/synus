package connectors

import "sync"

var (
	embeddedOnce    sync.Once
	embeddedEntries []CatalogEntry
)

// EmbeddedCatalog returns the catalog compiled into the binary (a copy of
// connectors-catalog/catalog.json). Used where no Manager is configured, e.g.
// to name the connectors a bot template asks for.
func EmbeddedCatalog() []CatalogEntry {
	embeddedOnce.Do(func() {
		es, _, err := parseCatalog(embeddedCatalog)
		if err != nil {
			es = []CatalogEntry{}
		}
		embeddedEntries = es
	})
	return embeddedEntries
}
