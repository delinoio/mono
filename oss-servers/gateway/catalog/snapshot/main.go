// SPDX-License-Identifier: Apache-2.0

// Command snapshot refreshes provider discovery metadata at release candidate time.
// It also refreshes the models.dev prices and capabilities of curated presets.
// Inspect the CSV and JSONL diffs before committing changes to names, aliases
// and prices.
package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/delinoio/mono/oss-servers/gateway/catalog"
)

const (
	router = "https://openrouter.ai/api/v1/providers"
	lite   = "https://docs.litellm.ai/docs/providers"
)

func fetch(source string) []byte {
	client := http.Client{Timeout: 30 * time.Second}
	resp, err := client.Get(source)
	if err != nil {
		log.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		log.Fatal(resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil || len(data) == 8<<20 {
		log.Fatal("cannot read complete source")
	}
	return data
}

var (
	card     = regexp.MustCompile(`(?s)<a class="card_[^"]*" href="(/docs/providers/[^"]+)">(.*?)</a>`)
	name     = regexp.MustCompile(`<span class="name_[^"]*">([^<]+)</span>`)
	prefix   = regexp.MustCompile(`<code class="prefix_[^"]*">([^<]+)`)
	category = regexp.MustCompile(`<span class="meta_[^"]*">([^<]+)`)
)

func extract(re *regexp.Regexp, s string) string {
	if match := re.FindStringSubmatch(s); match != nil {
		return html.UnescapeString(strings.TrimSpace(match[1]))
	}
	return ""
}

// Fail on unfamiliar markup instead of silently dropping entries.
func compile(date string, providers, page []byte) ([][]string, error) {
	var fromRouter struct {
		Data []struct {
			Slug, Name  string
			Datacenters []string
			Privacy     string `json:"privacy_policy_url"`
		}
	}
	if err := json.Unmarshal(providers, &fromRouter); err != nil {
		return nil, err
	}
	cards := card.FindAllStringSubmatch(string(page), -1)
	if len(fromRouter.Data) == 0 || len(cards) == 0 || len(cards) != bytes.Count(page, []byte(`<a class="card_`)) {
		return nil, errors.New("incomplete catalog")
	}
	var rows [][]string
	for _, p := range fromRouter.Data {
		slices.Sort(p.Datacenters)
		rows = append(rows, []string{date, "openrouter", p.Slug, p.Name, router, strings.Join(p.Datacenters, " "), p.Privacy, ""})
	}
	for _, c := range cards {
		id := strings.TrimSuffix(extract(prefix, c[2]), "/")
		if id == "" {
			id = strings.TrimPrefix(c[1], "/docs/providers/")
		}
		rows = append(rows, []string{date, "litellm", id, extract(name, c[2]), "https://docs.litellm.ai" + c[1], "", "", extract(category, c[2])})
	}
	for _, row := range rows {
		if row[2] == "" || row[3] == "" {
			return nil, errors.New("missing provider identity")
		}
	}
	slices.SortFunc(rows, slices.Compare[[]string])
	header := []string{"date", "source", "id", "name", "url", "data_centers", "privacy_policy", "description"}
	return append([][]string{header}, rows...), nil
}

// modelsDev replaces the embedded price reference. It starts without the last
// snapshot, so that a provider that models.dev renamed is visible in the diff.
func modelsDev(now time.Time) error {
	raw, _, err := catalog.DownloadReference(context.Background(), nil, catalog.ModelsDevURL, "")
	if err != nil {
		return err
	}
	reference, err := catalog.ParseReference(raw, nil, now)
	if err != nil {
		return err
	}
	encoded, err := reference.Encode()
	if err != nil {
		return err
	}
	if err := os.WriteFile("modelsdev.jsonl", encoded, 0644); err != nil {
		return err
	}
	fmt.Printf("Captured models.dev data of %d providers\n", len(reference.Providers))
	return nil
}

func main() {
	if err := modelsDev(time.Now().Truncate(time.Second)); err != nil {
		log.Fatal(err)
	}
	rows, err := compile(time.Now().UTC().Format(time.DateOnly), fetch(router), fetch(lite))
	if err != nil {
		log.Fatal(err)
	}
	var buf bytes.Buffer
	if err := csv.NewWriter(&buf).WriteAll(rows); err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile("providers.csv", buf.Bytes(), 0644); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("Captured %d source entries\n", len(rows)-1)
}
