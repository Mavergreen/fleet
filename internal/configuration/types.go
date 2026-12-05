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

type Requirement struct {
	Rule       string `json:"rule"`
	Subject    string `json:"subject"`
	Capability string `json:"capability"`
	Desired    string `json:"desired"`
	Scope      string `json:"scope"`
	Revision   string `json:"revision"`
}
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
type Verdict struct {
	Rule     string `json:"rule"`
	Status   string `json:"status"`
	Subject  string `json:"subject"`
	Observed string `json:"observed"`
	Remedy   string `json:"remedy"`
}
type Operation struct {
	Rule           string `json:"rule"`
	Subject        string `json:"subject"`
	Provider       string `json:"provider"`
	Name           string `json:"operation"`
	Desired        string `json:"desired"`
	ObservedDigest string `json:"observed_digest"`
	Authority      string `json:"authority"`
}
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
	ResourceDigest    string      `json:"resource_digest,omitempty"`
	Principal         string      `json:"principal"`
	PrincipalID       int64       `json:"principal_id"`
	ObservationDigest string      `json:"observation_digest"`
	Operations        []Operation `json:"operations"`
}
type Result struct {
	Operation Operation `json:"operation"`
	Submitted bool      `json:"submitted"` // Successful submission response was received.
	Verified  bool      `json:"verified"`  // Fresh source-bound readback verified the desired state.
	Detail    string    `json:"detail"`
}
type RunResult struct {
	Stdout   []byte
	ExitCode int
}
type PolicyRunner interface {
	Run(context.Context, []string, []byte) (RunResult, error)
}
