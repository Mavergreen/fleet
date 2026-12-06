package configuration

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

var ErrProtocol = errors.New("invalid Shipyard policy protocol")
var ErrUnavailable = errors.New("trusted Shipyard policy unavailable")

// Policy invokes only pure installed-policy verbs, never the remote facade.
type Policy struct {
	Runner PolicyRunner
	// ApplyOriginKnown records a matching origin from the initial audit.
	ApplyOriginKnown bool
}

func encodeField(value string) (string, error) {
	if !utf8.ValidString(value) {
		return "", ErrProtocol
	}
	var out strings.Builder
	for i := 0; i < len(value); i++ {
		c := value[i]
		switch c {
		case '%':
			out.WriteString("%25")
		case '\t':
			out.WriteString("%09")
		case '\n':
			out.WriteString("%0A")
		case '\r':
			out.WriteString("%0D")
		default:
			if c < 32 {
				return "", ErrProtocol
			}
			out.WriteByte(c)
		}
	}
	return out.String(), nil
}
func decodeField(value string) (string, error) {
	if !utf8.ValidString(value) {
		return "", ErrProtocol
	}
	var out strings.Builder
	for i := 0; i < len(value); i++ {
		c := value[i]
		if c < 32 {
			return "", ErrProtocol
		}
		if c != '%' {
			out.WriteByte(c)
			continue
		}
		if i+2 >= len(value) {
			return "", ErrProtocol
		}
		switch value[i : i+3] {
		case "%25":
			out.WriteByte('%')
		case "%09":
			out.WriteByte('\t')
		case "%0A":
			out.WriteByte('\n')
		case "%0D":
			out.WriteByte('\r')
		default:
			return "", ErrProtocol
		}
		i += 2
	}
	return out.String(), nil
}
func wire(rows [][]string) ([]byte, error) {
	return wireSchema("shipyard-remote/v1", rows)
}
func wireSchema(schema string, rows [][]string) ([]byte, error) {
	var out strings.Builder
	out.WriteString("schema\t" + schema + "\n")
	for _, row := range rows {
		for i, v := range row {
			if i > 0 {
				out.WriteByte('\t')
			}
			e, err := encodeField(v)
			if err != nil {
				return nil, err
			}
			out.WriteString(e)
		}
		out.WriteByte('\n')
	}
	fmt.Fprintf(&out, "end\t%d\n", len(rows))
	return []byte(out.String()), nil
}
func parseWire(data []byte) ([][]string, error) {
	return parseFrame(data, "shipyard-remote/v1")
}
func parseFrame(data []byte, schema string) ([][]string, error) {
	text := string(data)
	if strings.HasSuffix(text, "\n") {
		text = strings.TrimSuffix(text, "\n")
	}
	lines := strings.Split(text, "\n")
	if len(lines) < 2 || lines[0] != "schema\t"+schema {
		return nil, ErrProtocol
	}
	var rows [][]string
	for i, line := range lines[1:] {
		raw := strings.Split(line, "\t")
		if len(raw) == 2 && raw[0] == "end" {
			count, err := strconv.Atoi(raw[1])
			if err != nil || raw[1] != strconv.Itoa(count) || count != len(rows) || i != len(lines)-2 {
				return nil, ErrProtocol
			}
			return rows, nil
		}
		row := make([]string, len(raw))
		for j, field := range raw {
			v, err := decodeField(field)
			if err != nil {
				return nil, err
			}
			row[j] = v
		}
		rows = append(rows, row)
	}
	return nil, ErrProtocol
}
func digest(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, c := range value {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}
func commitRevision(value string) bool {
	if len(value) != 40 {
		return false
	}
	for _, c := range value {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}
func identitiesOf(rows [][]string, kind string) (map[string]string, error) {
	ids := map[string]string{}
	for _, row := range rows {
		if len(row) == 0 {
			return nil, ErrProtocol
		}
		if row[0] != "identity" {
			continue
		}
		if len(row) != 3 || row[2] == "" || ids[row[1]] != "" {
			return nil, ErrProtocol
		}
		switch row[1] {
		case "kind", "policy-version", "repository", "source-revision", "source-sha256":
		default:
			return nil, ErrProtocol
		}
		ids[row[1]] = row[2]
	}
	if len(ids) != 5 || ids["kind"] != kind || !digest(ids["source-sha256"]) {
		return nil, ErrProtocol
	}
	return ids, nil
}
func headers(kind string, d Desired) [][]string {
	return [][]string{{"identity", "kind", kind}, {"identity", "policy-version", d.PolicyVersion}, {"identity", "repository", d.Repository}, {"identity", "source-revision", d.Revision}, {"identity", "source-sha256", d.SourceDigest}}
}
func key(rule, subject string) string { return rule + "\x00" + subject }
func capability(value string) bool {
	switch value {
	case "github-automerge", "github-required-checks", "github-actions-policy", "github-secret-eligibility", "github-secret-runtime", "github-app-access", "github-package-access", "github-topics", "github-repository-visibility", "github-organization-secret-shadowing":
		return true
	}
	return false
}
func (p Policy) Export(ctx context.Context, root, repository, revision string) (Desired, error) {
	if p.Runner == nil {
		return Desired{}, ErrUnavailable
	}
	result, err := p.Runner.Run(ctx, []string{"export", "--root", root, "--repo", repository, "--revision", revision}, nil)
	if err != nil {
		return Desired{}, fmt.Errorf("%w: export invocation failed", ErrUnavailable)
	}
	if result.ExitCode != 0 {
		return Desired{}, fmt.Errorf("%w: export exit %d", ErrUnavailable, result.ExitCode)
	}
	rows, err := parseWire(result.Stdout)
	if err != nil {
		return Desired{}, err
	}
	ids, err := identitiesOf(rows, "desired")
	if err != nil {
		return Desired{}, err
	}
	if !commitRevision(ids["source-revision"]) {
		return Desired{}, ErrProtocol
	}
	if revision == "HEAD" {
		revision = ids["source-revision"]
	}
	if ids["repository"] != repository || ids["source-revision"] != revision {
		return Desired{}, ErrProtocol
	}
	d := Desired{Root: root, Repository: repository, PolicyVersion: ids["policy-version"], Revision: revision, SourceDigest: ids["source-sha256"], Requirements: []Requirement{}}
	seen := map[string]bool{}
	for _, row := range rows {
		if row[0] == "identity" {
			continue
		}
		if len(row) != 7 || row[0] != "desired" || !capability(row[3]) || row[1] == "" || row[2] == "" || row[4] == "" || row[5] == "" || row[6] != revision || seen[key(row[1], row[2])] {
			return Desired{}, ErrProtocol
		}
		seen[key(row[1], row[2])] = true
		d.Requirements = append(d.Requirements, Requirement{row[1], row[2], row[3], row[4], row[5], row[6]})
	}
	if len(d.Requirements) == 0 {
		return Desired{}, ErrProtocol
	}
	return d, nil
}
func validObservation(status ObservationStatus) bool {
	switch status {
	case Observed, Missing, CannotRead, Denied, Transient, UnsupportedToken:
		return true
	}
	return false
}
func validOperation(op Operation) bool {
	switch op.Provider {
	case "api", "browser", "interaction":
	default:
		return false
	}
	switch op.Name {
	case "set-repository-automerge", "set-required-checks", "set-actions-policy", "grant-secret-repository", "grant-app-repository", "grant-package-repository", "set-topics":
		return op.Provider != "interaction"
	case "request-existing-signing-key", "request-account-capability", "request-browser-interaction":
		return op.Provider == "interaction"
	}
	return false
}
func (p Policy) Evaluate(ctx context.Context, d Desired, observations []Observation) (Evaluation, error) {
	if p.Runner == nil {
		return Evaluation{}, ErrUnavailable
	}
	rows := headers("observations", d)
	required := map[string]bool{}
	for _, r := range d.Requirements {
		required[key(r.Rule, r.Subject)] = true
		rows = append(rows, []string{"desired", r.Rule, r.Subject, r.Capability, r.Desired, r.Scope, r.Revision})
	}
	seenObservation := map[string]bool{}
	observedFacts := map[string]Observation{}
	for _, o := range observations {
		k := key(o.Rule, o.Subject)
		if !required[k] || seenObservation[k] || !validObservation(o.Status) || o.Principal == "" || o.Locator == "" || o.SampledAt == "" {
			return Evaluation{}, ErrProtocol
		}
		seenObservation[k] = true
		observedFacts[k] = o
		rows = append(rows, []string{"observation", o.Rule, o.Subject, o.Principal, string(o.Status), o.Value, o.Locator, o.SampledAt})
	}
	input, err := wire(rows)
	if err != nil {
		return Evaluation{}, err
	}
	result, err := p.Runner.Run(ctx, []string{"evaluate"}, input)
	if err != nil {
		return Evaluation{}, ErrUnavailable
	}
	if result.ExitCode < 0 || result.ExitCode > 2 {
		return Evaluation{}, ErrUnavailable
	}
	rows, err = parseWire(result.Stdout)
	if err != nil {
		return Evaluation{}, err
	}
	ids, err := identitiesOf(rows, "evaluation")
	if err != nil {
		return Evaluation{}, err
	}
	if ids["repository"] != d.Repository || ids["source-revision"] != d.Revision || ids["source-sha256"] != d.SourceDigest || ids["policy-version"] != d.PolicyVersion {
		return Evaluation{}, ErrProtocol
	}
	evaluation := Evaluation{Verdicts: []Verdict{}, Operations: []Operation{}}
	seenVerdict := map[string]string{}
	counts := map[string]int{}
	var summary []string
	for _, row := range rows {
		switch row[0] {
		case "identity":
		case "result":
			if len(row) != 6 || !required[key(row[1], row[3])] || seenVerdict[key(row[1], row[3])] != "" {
				return Evaluation{}, ErrProtocol
			}
			switch row[2] {
			case "pass", "fail", "blocked", "exempt-with-record", "not-applicable":
			default:
				return Evaluation{}, ErrProtocol
			}
			seenVerdict[key(row[1], row[3])] = row[2]
			counts[row[2]]++
			evaluation.Verdicts = append(evaluation.Verdicts, Verdict{row[1], row[2], row[3], row[4], row[5]})
		case "intent":
			if len(row) != 8 || !required[key(row[1], row[2])] || !digest(row[6]) || row[7] == "" {
				return Evaluation{}, ErrProtocol
			}
			op := Operation{row[1], row[2], row[3], row[4], row[5], row[6], row[7]}
			if !validOperation(op) {
				return Evaluation{}, ErrProtocol
			}
			evaluation.Operations = append(evaluation.Operations, op)
		case "summary":
			if summary != nil || len(row) != 8 {
				return Evaluation{}, ErrProtocol
			}
			summary = row
		default:
			return Evaluation{}, ErrProtocol
		}
	}
	if len(seenVerdict) != len(required) || len(required) == 0 || summary == nil {
		return Evaluation{}, ErrProtocol
	}
	evaluation.Complete = counts["blocked"] == 0
	if summary[1] != strconv.FormatBool(evaluation.Complete) {
		return Evaluation{}, ErrProtocol
	}
	expected := []int{counts["pass"], counts["fail"], counts["blocked"], counts["exempt-with-record"], counts["not-applicable"], len(evaluation.Operations)}
	for i, n := range expected {
		if summary[i+2] != strconv.Itoa(n) {
			return Evaluation{}, ErrProtocol
		}
	}
	for _, op := range evaluation.Operations {
		o, exists := observedFacts[key(op.Rule, op.Subject)]
		binding, bindingErr := observationBinding(o)
		if !exists || bindingErr != nil || (o.Status != Observed && o.Status != Missing) || op.ObservedDigest != binding || seenVerdict[key(op.Rule, op.Subject)] != "fail" {
			return Evaluation{}, ErrProtocol
		}
	}
	wantExit := 0
	if counts["fail"] > 0 {
		wantExit = 1
	}
	if counts["blocked"] > 0 {
		wantExit = 2
	}
	if result.ExitCode != wantExit {
		return Evaluation{}, ErrProtocol
	}
	return evaluation, nil
}
