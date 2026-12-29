package catalog

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"testing"
	"unicode"
)

func TestBundledConnectorChineseCopyCoversCatalog(t *testing.T) {
	data, err := os.ReadFile("../../../../apps/shared/locales/connector-tool-labels.json")
	if err != nil {
		t.Fatal(err)
	}
	var labels map[string][]string
	if err := json.Unmarshal(data, &labels); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile("../../../../apps/shared/locales/connector-detail-labels.json")
	if err != nil {
		t.Fatal(err)
	}
	var details struct {
		Names, Labels, Notes map[string]map[string]string
	}
	if err := json.Unmarshal(data, &details); err != nil {
		t.Fatal(err)
	}
	hasHan := func(s string) bool {
		return strings.ContainsFunc(s, func(r rune) bool { return unicode.Is(unicode.Han, r) })
	}
	englishRun := regexp.MustCompile(`(?:[a-zA-Z]+[ \t]+){3,}[a-zA-Z]+`)
	proseWord := regexp.MustCompile(`(?i)\b(?:this|these|will|must|should|can|when|without|retrieve|available|supported|with|used|attempting|by)\b`)
	checkCopy := func(id string, text map[string]string) {
		t.Helper()
		for _, locale := range []string{"zh-CN", "zh-TW"} {
			value := text[locale]
			if !hasHan(value) {
				t.Errorf("%s (%s): missing or partly untranslated copy: %q", id, locale, value)
			}
			for _, fragment := range englishRun.FindAllString(value, -1) {
				if len(strings.Fields(fragment)) >= 7 || proseWord.MatchString(fragment) {
					t.Errorf("%s (%s): untranslated phrase %q", id, locale, fragment)
				}
			}
		}
	}
	total := 0
	for _, app := range desktopConnectorCatalog().Apps {
		setup, err := Details(app.ID)
		if err != nil {
			t.Fatal(err)
		}
		checkCopy(app.ID+" summary", setup.Summary)
		if len(setup.Overview) != 0 {
			checkCopy(app.ID+" overview", setup.Overview)
		}
		if names := details.Names[app.ID]; names["zh-CN"] == "" || names["zh-TW"] == "" {
			t.Errorf("%s: missing localized display names", app.ID)
		}
		for _, method := range setup.Methods {
			checkCopy(app.ID+" method "+method.Type, details.Labels[method.Label])
			for _, field := range method.Fields {
				checkCopy(app.ID+" field "+field.ID, details.Labels[field.Label])
				if field.Description != "" {
					checkCopy(app.ID+" field help "+field.ID, details.Notes[field.Description])
				}
			}
		}
		total += len(setup.Tools)
		for id, description := range setup.Tools {
			names := labels[id]
			if len(names) != 2 || !hasHan(names[0]) || !hasHan(names[1]) ||
				strings.ContainsAny(names[0], "()\uff08\uff09") || strings.ContainsAny(names[1], "()\uff08\uff09") {
				t.Errorf("%s: expected Chinese tool names without parentheses", id)
			}
			checkCopy(id+" description", description)
		}
	}
	if len(labels) != total {
		t.Errorf("found %d tool names for %d bundled actions", len(labels), total)
	}
}

func TestBundledConnectorCatalogMatchesReleaseManifest(t *testing.T) {
	archive := desktopConnectorArchive()
	var manifest struct {
		Format               int
		OpenConnectorVersion string
		ManagedOAuth         []string
		ContentSha256        string
	}
	f, err := archive.Open("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	err = json.NewDecoder(f).Decode(&manifest)
	f.Close()
	if err != nil || manifest.Format != 1 || manifest.OpenConnectorVersion == "" || len(manifest.ManagedOAuth) == 0 {
		t.Fatalf("invalid release manifest: %+v, %v", manifest, err)
	}
	hash := sha256.New()
	for _, file := range archive.File {
		if file.Name == "manifest.json" {
			continue
		}
		r, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(hash, "%s\x00", file.Name)
		_, err = io.Copy(hash, r)
		r.Close()
		if err != nil {
			t.Fatal(err)
		}
		hash.Write([]byte{0})
	}
	if got := fmt.Sprintf("%x", hash.Sum(nil)); got != manifest.ContentSha256 {
		t.Fatalf("bundle contents do not match release: got %s, want %s", got, manifest.ContentSha256)
	}
	for _, id := range manifest.ManagedOAuth {
		ok := false
		for _, method := range desktopConnectorCatalog().Setups[id].Methods {
			ok = ok || method.Type == "oauth2" && method.Managed
		}
		if !ok {
			t.Errorf("missing managed OAuth for %s", id)
		}
	}
}
