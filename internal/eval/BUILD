go_library(
    name = "eval",
    srcs = [
        "data.go",
        "eval.go",
        "report.go",
    ],
    resources = glob(["data/*"]),
    visibility = ["//cmd/punk-eval:all"],
    deps = [
        "///third_party/go/github.com_google_uuid//:uuid",
        "//internal/domain",
        "//internal/embedder",
        "//internal/orgsync",
        "//internal/service",
        "//internal/store/memory",
    ],
)

go_test(
    name = "eval_test",
    srcs = ["eval_test.go"],
    resources = glob(["data/*"]),
    deps = [
        ":eval",
        "//internal/domain",
        "//internal/embedder",
    ],
)
