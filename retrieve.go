package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
)

// Only the operator can opt into embedding. No endpoint comes from a document or tool argument.
var embeddingURL = "http://127.0.0.1:11434/api/embed"

func embed(model, input string) ([]float64, error) {
	data, _ := json.Marshal(map[string]any{"model": model, "input": input, "truncate": false})
	client := http.Client{Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Post(embeddingURL, "application/json", bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out struct{ Embeddings [][]float64 }
	if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&out) != nil || len(out.Embeddings) != 1 || len(out.Embeddings[0]) == 0 {
		return nil, fmt.Errorf("embedding failed (%s): check your local Ollama model or unset SPECKO_EMBED_MODEL", resp.Status)
	}
	return out.Embeddings[0], nil
}

func cosine(a, b []float64) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, x, y float64
	for i, v := range a {
		dot += v * b[i]
		x += v * v
		y += b[i] * b[i]
	}
	if x*y == 0 {
		return 0
	}
	return dot / math.Sqrt(x*y)
}

type hit struct {
	Path    string `json:"path"`
	Heading string `json:"heading"`
	Line    int    `json:"line"`
	Text    string `json:"text"`
	Reason  string `json:"reason"`
	score   float64
}
type results struct {
	Revision  string `json:"revision"`
	Hits      []hit  `json:"hits"`
	Truncated bool   `json:"truncated"`
}
type query struct {
	Query  string `json:"query,omitempty"`
	Task   string `json:"task,omitempty"`
	Path   string `json:"path,omitempty"`
	Line   int    `json:"line,omitempty"`
	Budget int    `json:"budget,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

func tokens(s string) map[string]bool {
	out := map[string]bool{}
	for _, word := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		out[word] = true
	}
	return out
}

func (idx catalog) related(name string) map[string]bool {
	links := map[string]bool{}
	ids := map[string]bool{}
	for _, p := range idx.Files[name].Sections {
		for _, dest := range p.Links {
			links[dest] = true
		}
		for _, id := range requirement.FindAllString(p.Text, -1) {
			ids[id] = true
		}
	}
	for other, doc := range idx.Files {
		for _, p := range doc.Sections {
			if slices.Contains(p.Links, name) {
				links[other] = true
			}
			for _, id := range requirement.FindAllString(p.Text, -1) {
				if ids[id] {
					links[other] = true
				}
			}
		}
	}
	delete(links, name)
	return links
}

func (idx catalog) retrieve(mode string, q query) (results, error) {
	out := results{Revision: idx.Revision, Hits: []hit{}}
	if q.Budget == 0 {
		q.Budget = 4000
	}
	if q.Limit == 0 {
		q.Limit = 10
	}
	if q.Budget < 1 || q.Budget > 32000 || q.Limit < 1 || q.Limit > 100 || q.Line < 0 {
		return out, errors.New("budget must be 1..32000, limit 1..100 and line nonnegative")
	}
	term := strings.TrimSpace(q.Query)
	if mode == "context" && q.Task != "" {
		term = strings.TrimSpace(q.Task)
	}
	var vec []float64
	var related map[string]bool
	if mode == "read" || mode == "related" {
		if _, ok := idx.Files[q.Path]; !ok {
			return out, errors.New("document unavailable")
		}
		if mode == "related" {
			related = idx.related(q.Path)
		}
	} else {
		if term == "" {
			return out, errors.New("provide a search query or task")
		}
		if idx.Model != "" {
			var err error
			vec, err = embed(idx.Model, term)
			if err != nil {
				return out, err
			}
		}
	}
	words := tokens(term)
	var hits []hit
	for name, doc := range idx.Files {
		for _, p := range doc.Sections {
			h := hit{Path: name, Heading: p.Heading, Line: p.Line, Text: p.Text}
			switch mode {
			case "read":
				if name != q.Path || (q.Line > 0 && q.Line != p.Line) {
					continue
				}
				h.Reason = "source"
			case "related":
				if !related[name] {
					continue
				}
				h.Reason = "linked document"
			default:
				title, body := tokens(name+" "+p.Heading), tokens(p.Text)
				for w := range words {
					if title[w] {
						h.score += 3
					}
					if body[w] {
						h.score++
					}
				}
				if strings.Contains(strings.ToLower(p.Text), strings.ToLower(term)) {
					h.score += 5
				}
				h.Reason = "text"
				if similarity := cosine(vec, p.Vector); similarity > .35 {
					if h.score == 0 {
						h.Reason = "semantic"
					} else {
						h.Reason = "text + semantic"
					}
					h.score += similarity * 4
				}
				if h.score == 0 {
					continue
				}
			}
			hits = append(hits, h)
		}
	}
	rank := func() {
		sort.Slice(hits, func(i, j int) bool {
			a, b := hits[i], hits[j]
			if a.score != b.score {
				return a.score > b.score
			}
			if a.Path != b.Path {
				return a.Path < b.Path
			}
			return a.Line < b.Line
		})
	}
	rank()
	if mode == "context" && len(hits) > 0 {
		primary := hits[0].Path
		links := idx.related(primary)
		top := hits[0].score
		seen := map[string]map[int]bool{}
		for _, h := range hits {
			if seen[h.Path] == nil {
				seen[h.Path] = map[int]bool{}
			}
			seen[h.Path][h.Line] = true
		}
		for name, doc := range idx.Files {
			if name != primary && !links[name] {
				continue
			}
			for _, p := range doc.Sections {
				if seen[name][p.Line] {
					continue
				}
				if name == primary && !strings.Contains(strings.ToLower(p.Heading), "invariant") {
					continue
				}
				hits = append(hits, hit{name, p.Heading, p.Line, p.Text, "linked context", top * .45})
			}
		}
		for i, h := range hits {
			if (h.Path == primary || links[h.Path]) && strings.Contains(strings.ToLower(h.Heading), "invariant") {
				hits[i].score = top + 1
				hits[i].Reason = "invariant"
			}
		}
		rank()
	}
	// Budget is a conservative byte-based approximation for source text only.
	left := q.Budget * 3
	for _, h := range hits {
		if left <= 0 || len(out.Hits) >= q.Limit {
			out.Truncated = true
			break
		}
		if len(h.Text) > left {
			h.Text = strings.ToValidUTF8(h.Text[:left], "")
			out.Truncated = true
		}
		left -= len(h.Text)
		out.Hits = append(out.Hits, h)
	}
	return out, nil
}
