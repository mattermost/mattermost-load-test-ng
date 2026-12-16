package terraform

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"time"

	"github.com/mattermost/mattermost-load-test-ng/deployment"
)

const (
	// Name of the file where the generated values will be persisted.
	// The directory is always inferred from deployment.Config
	genValuesFileName = "generatedvalues.json"
)

// GeneratedValues is a struct containing values generated automatically during
// the deployment, not user-defined.
type GeneratedValues struct {
	GrafanaAdminPassword string `json:"GrafanaAdminPassword"`
	// LoadTestRuns records the start and stop times of every load-test run
	// started in this deployment. The exporter uses them to know which time
	// windows hold the test data.
	LoadTestRuns []RunWindow `json:"LoadTestRuns,omitempty"`
	// LastExport records the last successful results export of this deployment.
	LastExport *ExportRecord `json:"LastExport,omitempty"`
}

// RunWindow is the time window of a single load-test run.
type RunWindow struct {
	// Label identifies the run, e.g. the build label in a comparison.
	Label string    `json:"Label,omitempty"`
	Start time.Time `json:"Start"`
	// Stop is zero while the run is still in progress.
	Stop time.Time `json:"Stop,omitzero"`
}

// ExportRecord describes a results export.
type ExportRecord struct {
	Time      time.Time `json:"Time"`
	Locations []string  `json:"Locations"`
}

// LastRunStart returns the start time of the most recent load-test run, or the
// zero time if no run has been recorded.
func (v GeneratedValues) LastRunStart() time.Time {
	if len(v.LoadTestRuns) == 0 {
		return time.Time{}
	}
	return v.LoadTestRuns[len(v.LoadTestRuns)-1].Start
}

// NeedsExport returns true if a load-test run was recorded after the last export.
func (v GeneratedValues) NeedsExport() bool {
	if len(v.LoadTestRuns) == 0 {
		return false
	}
	if v.LastExport == nil {
		return true
	}
	return v.LastRunStart().After(v.LastExport.Time)
}

func (v GeneratedValues) Sanitize() GeneratedValues {
	v.GrafanaAdminPassword = "********"
	return v
}

func getValuesPath(id string, cfg deployment.Config) string {
	fileName := genValuesFileName
	if id != "" {
		fileName = id + "_" + genValuesFileName
	}
	return path.Join(cfg.TerraformStateDir, fileName)
}

func openValuesFile(id string, cfg deployment.Config) (*os.File, error) {
	path := getValuesPath(id, cfg)
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0644)
	if err != nil {
		return nil, fmt.Errorf("unable to open file %q: %w", path, err)
	}

	return file, nil
}

func readGenValues(id string, cfg deployment.Config) (*GeneratedValues, error) {
	file, err := openValuesFile(id, cfg)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	contents, err := io.ReadAll(file)
	if err != nil {
		return nil, fmt.Errorf("unable to read contents: %w", err)
	}

	if len(contents) == 0 {
		return &GeneratedValues{}, nil
	}

	var values GeneratedValues
	if err := json.Unmarshal(contents, &values); err != nil {
		return nil, fmt.Errorf("unable to unmarshal read content %q: %w", string(contents), err)
	}

	return &values, nil
}

func persistGeneratedValues(id string, cfg deployment.Config, genValues *GeneratedValues) error {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(genValues); err != nil {
		return fmt.Errorf("unable to encode generated values: %w", err)
	}

	// Write to a temporary file and rename it, so a crash or a concurrent
	// reader never sees a truncated file.
	path := getValuesPath(id, cfg)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, buf.Bytes(), 0644); err != nil {
		return fmt.Errorf("unable to write file %q: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("unable to replace file %q: %w", path, err)
	}

	return nil
}

// UpdateGeneratedValues re-reads the generated values from disk, applies fn to
// them, persists the result and refreshes the in-memory copy. Re-reading first
// avoids clobbering values written by another ltctl process (e.g. `loadtest stop`
// running while `loadtest start -sync` is still polling).
func (t *Terraform) UpdateGeneratedValues(fn func(v *GeneratedValues)) error {
	t.genValuesMut.Lock()
	defer t.genValuesMut.Unlock()

	values, err := readGenValues(t.id, *t.config)
	if err != nil {
		return fmt.Errorf("unable to read generated values: %w", err)
	}

	before, _ := json.Marshal(values)
	fn(values)
	// Do not rewrite the file when nothing changed (e.g. polling the status
	// of a run that already has its stop time).
	if after, _ := json.Marshal(values); !bytes.Equal(before, after) {
		if err := persistGeneratedValues(t.id, *t.config, values); err != nil {
			return err
		}
	}

	t.genValues = values
	return nil
}

// RecordRunStart records the start of a new load-test run. A previous run
// that never got a stop time (ltctl died, or the coordinator was destroyed
// without a status) is closed at the new start, so it does not appear to last
// until the next export.
func (t *Terraform) RecordRunStart(start time.Time) error {
	start = start.UTC()
	return t.UpdateGeneratedValues(func(v *GeneratedValues) {
		if n := len(v.LoadTestRuns); n > 0 {
			last := &v.LoadTestRuns[n-1]
			if last.Stop.IsZero() && last.Start.Before(start) {
				last.Stop = start
			}
		}
		v.LoadTestRuns = append(v.LoadTestRuns, RunWindow{Start: start})
	})
}

// RecordRunStop records the stop time of the most recent load-test run if it
// does not have one yet.
func (t *Terraform) RecordRunStop(stop time.Time) error {
	if stop.IsZero() {
		return nil
	}
	return t.UpdateGeneratedValues(func(v *GeneratedValues) {
		if len(v.LoadTestRuns) == 0 {
			return
		}
		last := &v.LoadTestRuns[len(v.LoadTestRuns)-1]
		if !last.Stop.IsZero() || stop.Before(last.Start) {
			return
		}
		last.Stop = stop.UTC()
	})
}

// LabelLastRun sets the label of the most recent load-test run.
func (t *Terraform) LabelLastRun(label string) error {
	return t.UpdateGeneratedValues(func(v *GeneratedValues) {
		if len(v.LoadTestRuns) == 0 {
			return
		}
		v.LoadTestRuns[len(v.LoadTestRuns)-1].Label = label
	})
}

// RecordExport records a successful results export.
func (t *Terraform) RecordExport(at time.Time, locations []string) error {
	return t.UpdateGeneratedValues(func(v *GeneratedValues) {
		v.LastExport = &ExportRecord{Time: at.UTC(), Locations: locations}
	})
}
