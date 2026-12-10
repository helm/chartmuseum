/*
Copyright The Helm Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package repo

import (
	"encoding/json"
	"sort"
	"sync"
	"time"

	"github.com/Masterminds/semver/v3"
	"sigs.k8s.io/yaml"

	helm_repo "helm.sh/helm/v3/pkg/repo"
)

var (
	// IndexFileContentType is the http content-type header for index.yaml
	IndexFileContentType = "application/x-yaml"
	StatefileFilename    = "index-cache.yaml"
)

type (
	// ServerInfo contains extra data about the server
	ServerInfo struct {
		ContextPath string `json:"contextPath,omitempty"`
	}

	// IndexFile is a copy of Helm struct with extra data
	IndexFile struct {
		*helm_repo.IndexFile
		ServerInfo *ServerInfo `json:"serverInfo"`
	}

	// Index represents the repository index (index.yaml)
	Index struct {
		// cryptic JSON field names to minimize size saved in cache
		*IndexFile `json:"a"`
		RepoName   string `json:"b"`
		Raw        []byte `json:"c"`
		ChartURL   string `json:"d"`
		IndexLock  sync.RWMutex
		OutputJSON bool
		// SortBuildMetadata gives versions that only differ in build
		// metadata a stable order, instead of the Helm sort order
		SortBuildMetadata bool
	}
)

// NewIndex creates a new instance of Index
func NewIndex(chartURL string, repo string, serverInfo *ServerInfo, outputJSON bool) *Index {
	indexFile := &IndexFile{
		IndexFile:  &helm_repo.IndexFile{},
		ServerInfo: serverInfo,
	}
	index := Index{indexFile, repo, []byte{}, chartURL, sync.RWMutex{}, outputJSON, false}
	index.Entries = map[string]helm_repo.ChartVersions{}
	index.APIVersion = helm_repo.APIVersionV1
	index.Regenerate()
	return &index
}

// Regenerate sorts entries in index file and sets current time for generated key
func (index *Index) Regenerate() (err error) {
	if index.SortBuildMetadata {
		index.sortEntries()
	} else {
		index.SortEntries()
	}
	index.Generated = time.Now().Round(time.Second)

	var raw []byte
	if index.OutputJSON {
		raw, err = json.Marshal(index.IndexFile)
	} else {
		raw, err = yaml.Marshal(index.IndexFile)
	}
	if err != nil {
		return err
	}
	index.IndexLock.Lock()
	defer index.IndexLock.Unlock()
	index.Raw = raw
	index.UpdateMetrics()
	return nil
}

// sortEntries orders (used when SortBuildMetadata is set) the versions of every chart newest first, like the Helm
// implementation, but gives versions that only differ in their build metadata
// a stable order. Semver ignores build metadata when comparing, so 1.2.3 and
// 1.2.3+1.foo are equal for Helm and could end up in either order from one
// regeneration to the next. Of such versions the most recently created one
// comes first, and the build metadata decides when the timestamps match.
func (index *Index) sortEntries() {
	for _, versions := range index.Entries {
		sort.Stable(sort.Reverse(chartVersionsByPrecedence(versions)))
	}
}

type chartVersionsByPrecedence helm_repo.ChartVersions

func (c chartVersionsByPrecedence) Len() int { return len(c) }

func (c chartVersionsByPrecedence) Swap(i, j int) { c[i], c[j] = c[j], c[i] }

func (c chartVersionsByPrecedence) Less(a, b int) bool {
	// A version that fails to parse is pushed to the back.
	i, err := semver.NewVersion(c[a].Version)
	if err != nil {
		return true
	}
	j, err := semver.NewVersion(c[b].Version)
	if err != nil {
		return false
	}
	if cmp := i.Compare(j); cmp != 0 {
		return cmp < 0
	}
	if !c[a].Created.Equal(c[b].Created) {
		return c[a].Created.Before(c[b].Created)
	}
	return i.Metadata() < j.Metadata()
}

// RemoveEntry removes a chart version from index
func (index *Index) RemoveEntry(chartVersion *helm_repo.ChartVersion) {
	if entries, ok := index.Entries[chartVersion.Name]; ok {
		for i, cv := range entries {
			if cv.Version == chartVersion.Version {
				index.Entries[chartVersion.Name] = append(entries[:i],
					entries[i+1:]...)
				if len(index.Entries[chartVersion.Name]) == 0 {
					delete(index.Entries, chartVersion.Name)
				}
				break
			}
		}
	}
}

// AddEntry adds a chart version to index
func (index *Index) AddEntry(chartVersion *helm_repo.ChartVersion) {
	if _, ok := index.Entries[chartVersion.Name]; !ok {
		index.Entries[chartVersion.Name] = helm_repo.ChartVersions{}
	}
	//
	entries := index.Entries[chartVersion.Name]
	l := len(entries)
	for i := 1; i <= 5 && l-i >= 0; i++ {
		cv := entries[l-i]
		if cv.Version == chartVersion.Version {
			index.setChartURL(chartVersion)
			entries[l-i] = chartVersion
			return
		}
	}
	index.setChartURL(chartVersion)
	index.Entries[chartVersion.Name] = append(index.Entries[chartVersion.Name], chartVersion)
}

// HasEntry checks if index has already an entry
func (index *Index) HasEntry(chartVersion *helm_repo.ChartVersion) bool {
	if entries, ok := index.Entries[chartVersion.Name]; ok {
		for _, cv := range entries {
			if cv.Version == chartVersion.Version {
				return true
			}
		}
	}
	return false
}

// UpdateEntry updates a chart version in index
func (index *Index) UpdateEntry(chartVersion *helm_repo.ChartVersion) {
	if entries, ok := index.Entries[chartVersion.Name]; ok {
		for i, cv := range entries {
			if cv.Version == chartVersion.Version {
				index.setChartURL(chartVersion)
				entries[i] = chartVersion
				break
			}
		}
	}
}

func (index *Index) setChartURL(chartVersion *helm_repo.ChartVersion) {
	if index.ChartURL != "" {
		chartVersion.URLs[0] = index.ChartURL + "/" + chartVersion.URLs[0]
	}
}

// UpdateMetrics sets the Prometheus gauges from the index entries.
// Callers must synchronize access to the entries if the index is shared.
func (index *Index) UpdateMetrics() {
	nChartVersions := 0
	for _, chartVersions := range index.Entries {
		nChartVersions += len(chartVersions)
	}
	chartTotalGaugeVec.WithLabelValues(index.RepoName).Set(float64(len(index.Entries)))
	chartVersionTotalGaugeVec.WithLabelValues(index.RepoName).Set(float64(nChartVersions))
}
