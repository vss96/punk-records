go_test(
    name = "mcpserver_test",
    srcs = [
        "backend_test.go",
        "get_fact_test.go",
        "http_test.go",
    ],
    external = True,
    deps = [
        ":mcpserver",
        "///third_party/go/github.com_google_uuid//:uuid",
        "///third_party/go/github.com_modelcontextprotocol_go-sdk//mcp",
        "//internal/api",
        "//internal/domain",
        "//internal/embedder",
        "//internal/service",
        "//internal/store/memory",
    ],
)

go_library(
    name = "mcpserver",
    srcs = [
        "format.go",
        "http.go",
        "server.go",
    ],
    visibility = [
        "//cmd/punk-mcp:all",
        "//cmd/punkd:all",
    ],
    deps = [
        "///third_party/go/github.com_google_uuid//:uuid",
        "///third_party/go/github.com_modelcontextprotocol_go-sdk//auth",
        "///third_party/go/github.com_modelcontextprotocol_go-sdk//mcp",
        "//internal/api",
        "//internal/domain",
        "//internal/service",
        "//internal/version",
    ],
)

go_test(
    name = "mcpserver_internal_test",
    srcs = [
        "format_test.go",
        "server_test.go",
    ],
    deps = [
        ":mcpserver",
        "///third_party/go/github.com_google_uuid//:uuid",
        "///third_party/go/github.com_modelcontextprotocol_go-sdk//mcp",
        "///third_party/go/pgregory.net_rapid//:rapid",
        "//internal/domain",
        "//internal/embedder",
        "//internal/service",
        "//internal/store/memory",
    ],
)
