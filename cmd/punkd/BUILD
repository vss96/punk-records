go_binary(
    name = "punkd",
    srcs = ["main.go"],
    visibility = ["PUBLIC"],
    deps = [
        "//internal/api",
        "//internal/config",
        "//internal/embedder",
        "//internal/mcpserver",
        "//internal/service",
        "//internal/store",
        "//internal/store/memory",
        "//internal/store/postgres",
        "//internal/version",
    ],
)
