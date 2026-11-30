// Package contract holds the interface-freeze tests for Quipu 1.x (issue
// #27, docs/compatibility.md). It has no code of its own; the tests:
//
//   - compare every registered REST route (api.Router.Routes) with
//     docs/openapi.yaml in both directions, including which routes are
//     public, and the component schemas with the Go types they describe;
//   - snapshot the REST route list, the MCP tools (names, input and output
//     schemas) and the CLI command tree (commands, arguments, flags) in
//     testdata/*.golden.json.
//
// Adding an endpoint, tool, command or flag: describe it in
// docs/openapi.yaml (REST), then run
//
//	go test ./internal/contract -update
//
// and commit the changed golden files. Removing or renaming anything, or
// changing a type, is a breaking change: the tests refuse it even with
// -update unless QUIPU_ALLOW_BREAKING=1 is set, which is only for a new
// major version.
package contract
