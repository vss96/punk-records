go_library(
    name = "orgsync",
    srcs = ["orgsync.go"],
    visibility = [
        "//internal/cli:all",
        "//internal/eval:all",
    ],
    deps = [
        "///third_party/go/go.yaml.in_yaml_v3//:v3",
        "//internal/domain",
    ],
)

go_test(
    name = "orgsync_test",
    srcs = ["orgsync_test.go"],
    deps = [
        ":orgsync",
        "///third_party/go/go.yaml.in_yaml_v3//:v3",
        "//internal/embedder",
        "//internal/service",
        "//internal/store/memory",
    ],
)
