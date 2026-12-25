go_library(
    name = "config",
    srcs = ["config.go"],
    visibility = [
        "//cmd/punk-eval:all",
        "//cmd/punk-mcp:all",
        "//cmd/punkd:all",
        "//internal/cli:all",
    ],
    deps = [
        "//internal/domain",
        "//internal/embedder",
    ],
)

go_test(
    name = "config_test",
    srcs = ["config_test.go"],
    deps = [
        ":config",
        "///third_party/go/pgregory.net_rapid//:rapid",
        "//internal/domain",
    ],
)
