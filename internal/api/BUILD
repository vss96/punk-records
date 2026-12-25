go_library(
    name = "api",
    srcs = [
        "auth.go",
        "bulk.go",
        "client.go",
        "review.go",
        "server.go",
    ],
    visibility = [
        "//cmd/punk-mcp:all",
        "//cmd/punkd:all",
        "//e2e:all",
        "//internal/cli:all",
        "//internal/mcpserver:all",
    ],
    deps = [
        "///third_party/go/github.com_google_uuid//:uuid",
        "//internal/domain",
        "//internal/service",
    ],
)

go_test(
    name = "api_test",
    srcs = [
        "auth_test.go",
        "bulk_test.go",
        "hardening_test.go",
        "server_test.go",
        "transport_property_test.go",
    ],
    deps = [
        ":api",
        "///third_party/go/github.com_google_uuid//:uuid",
        "///third_party/go/pgregory.net_rapid//:rapid",
        "//internal/domain",
        "//internal/embedder",
        "//internal/service",
        "//internal/store/memory",
    ],
)
