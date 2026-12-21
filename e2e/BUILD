go_test(
    name = "e2e_test",
    srcs = ["e2e_test.go"],
    data = [
        "//cmd/punk-mcp",
        "//cmd/punkd",
    ],
    env = {
        "PUNK_E2E_PUNKD_BIN": "cmd/punkd/punkd",
        "PUNK_E2E_PUNK_MCP_BIN": "cmd/punk-mcp/punk-mcp",
        "TEST_DATABASE_URL": CONFIG.TEST_DATABASE_URL,
    },
    filter_srcs = False,
    labels = ["e2e"],
    deps = [
        "///third_party/go/github.com_google_uuid//:uuid",
        "///third_party/go/github.com_modelcontextprotocol_go-sdk//mcp",
        "//internal/api",
        "//internal/domain",
    ],
)
