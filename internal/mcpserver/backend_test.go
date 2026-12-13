package mcpserver_test

import (
	"github.com/vss96/punk-records/internal/api"
	"github.com/vss96/punk-records/internal/mcpserver"
	"github.com/vss96/punk-records/internal/service"
)

// Both backends punkd and punk-mcp wire into the MCP server (ADR-0005) must
// keep satisfying Backend; a signature drift fails the build here.
var (
	_ mcpserver.Backend = (*service.Service)(nil)
	_ mcpserver.Backend = (*api.Client)(nil)
)
