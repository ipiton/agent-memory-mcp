package server

import (
	"os"
	"sort"
	"strings"
	"testing"
)

const toolsDocPath = "../../docs/MCP_TOOLS.md"

// catalogedTools returns the tool names listed in the catalog tables of
// docs/MCP_TOOLS.md: the first cell of each row under a "| Tool | Description |"
// header. A name mentioned only in prose or in another table does not count.
func catalogedTools(t *testing.T) map[string]bool {
	t.Helper()
	raw, err := os.ReadFile(toolsDocPath)
	if err != nil {
		t.Fatalf("read %s: %v", toolsDocPath, err)
	}
	cataloged := map[string]bool{}
	inCatalog := false
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "|") {
			inCatalog = false
			continue
		}
		if line == "| Tool | Description |" {
			inCatalog = true
			continue
		}
		if !inCatalog {
			continue
		}
		cell := strings.TrimSpace(strings.SplitN(strings.TrimPrefix(line, "|"), "|", 2)[0])
		if strings.HasPrefix(cell, "`") && strings.HasSuffix(cell, "`") {
			cataloged[strings.Trim(cell, "`")] = true
		}
	}
	return cataloged
}

// TestEveryToolIsDocumented is the documentation gate (T171): every tool the
// server registers must have a catalog row in docs/MCP_TOOLS.md, and every
// catalog row must name a registered tool. Names come from the registry, the
// same definitions tools/list serves under the full profile.
func TestEveryToolIsDocumented(t *testing.T) {
	cataloged := catalogedTools(t)
	registered := map[string]bool{}
	var missing []string
	for _, d := range allToolDefsForTest() {
		registered[d.Name] = true
		if !cataloged[d.Name] {
			missing = append(missing, d.Name)
		}
	}
	var stale []string
	for name := range cataloged {
		if !registered[name] {
			stale = append(stale, name)
		}
	}
	sort.Strings(missing)
	sort.Strings(stale)
	if len(missing) > 0 {
		t.Errorf("registered tools without a row in a \"| Tool | Description |\" table of docs/MCP_TOOLS.md: %s", strings.Join(missing, ", "))
	}
	if len(stale) > 0 {
		t.Errorf("docs/MCP_TOOLS.md catalogs tools the server does not register: %s", strings.Join(stale, ", "))
	}
}
