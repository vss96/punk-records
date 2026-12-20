go_test(
    name = "mcpserver_test",
    srcs = ["backend_test.go"],
    external = True,
    deps = [
        ":mcpserver",
        "//internal/api",
        "//internal/service",
    ],
)

go_library(
    name = "mcpserver",
    srcs = ["server.go"],
    visibility = [
        "//cmd/punk-mcp:all",
        "//cmd/punkd:all",
    ],
    deps = [
        "///third_party/go/github.com_google_uuid//:uuid",
        "///third_party/go/github.com_modelcontextprotocol_go-sdk//mcp",
        "//internal/domain",
        "//internal/version",
    ],
)

go_test(
    name = "mcpserver_internal_test",
    srcs = ["server_test.go"],
    deps = [
        ":mcpserver",
        "///third_party/go/github.com_modelcontextprotocol_go-sdk//mcp",
        "//internal/domain",
        "//internal/embedder",
        "//internal/service",
        "//internal/store/memory",
    ],
)
