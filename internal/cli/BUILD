go_library(
    name = "cli",
    srcs = [
        "cli.go",
        "facts.go",
        "git.go",
        "keys.go",
        "org.go",
        "reembed.go",
        "review.go",
        "text.go",
        "verify.go",
    ],
    visibility = ["//cmd/punk:all"],
    deps = [
        "///third_party/go/github.com_google_uuid//:uuid",
        "///third_party/go/go.yaml.in_yaml_v3//:v3",
        "//internal/api",
        "//internal/config",
        "//internal/domain",
        "//internal/orgsync",
        "//internal/version",
    ],
)

go_test(
    name = "cli_test",
    srcs = [
        "cli_test.go",
        "keys_test.go",
        "reembed_test.go",
        "review_test.go",
        "text_test.go",
        "verify_test.go",
    ],
    deps = [
        ":cli",
        "//internal/api",
        "//internal/domain",
        "//internal/embedder",
        "//internal/service",
        "//internal/store/memory",
    ],
)
