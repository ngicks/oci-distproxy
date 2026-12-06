// Package conformance runs the OCI distribution-spec conformance suite
// against the server package.
//
// The test is behind the conformance build tag because it downloads and
// builds the suite and runs it for several minutes:
//
//	go test -tags conformance -count=1 -v ./internal/conformance/
package conformance
