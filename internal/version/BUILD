go_library(
    name = "version",
    srcs = ["version.go"],
    visibility = [
        "//cmd/punk-mcp:all",
        "//cmd/punkd:all",
        "//internal/cli:all",
        "//internal/mcpserver:all",
    ],
)

go_test(
    name = "version_test",
    srcs = ["version_test.go"],
    deps = [":version"],
)
