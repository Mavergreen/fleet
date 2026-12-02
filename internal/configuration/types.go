// Package configuration carries metadata between Fleet's authenticated providers
// and trusted Shipyard policy. It never stores a token or decides product policy.
package configuration

import "context"

type ObservationStatus string

const (
	Observed         ObservationStatus = "observed"
	Missing          ObservationStatus = "missing"
	CannotRead       ObservationStatus = "cannot-read"
	Denied           ObservationStatus = "denied"
	Transient        ObservationStatus = "transient"
	UnsupportedToken ObservationStatus = "unsupported-token"
)

type Requirement struct{ Rule, Subject, Capability, Desired, Scope, Revision string }
type Desired struct {
	Repository    string        `json:"repository"`
	PolicyVersion string        `json:"policy_version"`
	Revision      string        `json:"revision"`
	SourceDigest  string        `json:"source_digest"`
	Requirements  []Requirement `json:"requirements"`
	Root          string        `json:"-"`
}

// Value holds metadata or bounded proof results, never credential material.
type Observation struct {
	Rule, Subject, Principal  string
	Status                    ObservationStatus
	Value, Locator, SampledAt string
}
type Verdict struct{ Rule, Status, Subject, Observed, Remedy string }
type Operation struct{ Rule, Subject, Provider, Name, Desired, ObservedDigest, Authority string }
type Evaluation struct {
	Complete   bool        `json:"complete"`
	Verdicts   []Verdict   `json:"verdicts"`
	Operations []Operation `json:"operations"`
}

// Every apply must reobserve these bindings; a JSON file alone authorizes nothing.
type Plan struct {
	Repository        string      `json:"repository"`
	RepositoryID      int64       `json:"repository_id"`
	PolicyVersion     string      `json:"policy_version"`
	Revision          string      `json:"revision"`
	SourceDigest      string      `json:"source_digest"`
	DesiredDigest     string      `json:"desired_digest"`
	Principal         string      `json:"principal"`
	ObservationDigest string      `json:"observation_digest"`
	Operations        []Operation `json:"operations"`
}
type Result struct {
	Operation Operation `json:"operation"`
	Submitted bool      `json:"submitted"`
	Verified  bool      `json:"verified"`
	Detail    string    `json:"detail"`
}
type RunResult struct {
	Stdout   []byte
	ExitCode int
}
type PolicyRunner interface {
	Run(context.Context, []string, []byte) (RunResult, error)
}
