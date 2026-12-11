package doitpbc_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Shared code (canonical model, core, store, schema) must speak the PBC's
// vocabulary only. Vendor names and vendor field names belong in adapters.
var bannedExact = []string{"AccountId", "hs_object_id", "StageName", "dealstage", "lifecyclestage", "Opportunity"}
var bannedFold = []string{"salesforce", "hubspot"}

func TestNoVendorVocabularyInSharedCode(t *testing.T) {
	for _, dir := range []string{"canonical", "core", "store", "schema", "ports"} {
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			continue
		}
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || strings.HasSuffix(p, "_test.go") {
				return err
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			text := string(b)
			for _, w := range bannedExact {
				if strings.Contains(text, w) {
					t.Errorf("%s contains vendor term %q", p, w)
				}
			}
			lower := strings.ToLower(text)
			for _, w := range bannedFold {
				if strings.Contains(lower, w) {
					t.Errorf("%s contains vendor name %q", p, w)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
