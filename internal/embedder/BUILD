go_library(
    name = "embedder",
    srcs = [
        "embedder.go",
        "gemini.go",
        "localhash.go",
        "ollama.go",
        "openai.go",
    ],
    visibility = [
        "//cmd/punkd:all",
        "//internal/api:all",
        "//internal/cli:all",
        "//internal/mcpserver:all",
        "//internal/orgsync:all",
        "//internal/service:all",
    ],
    deps = ["//internal/domain"],
)

go_test(
    name = "embedder_test",
    srcs = ["embedder_test.go"],
    deps = [
        ":embedder",
        "//internal/domain",
    ],
)
