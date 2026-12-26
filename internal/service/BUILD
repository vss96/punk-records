go_library(
    name = "service",
    srcs = [
        "access.go",
        "bulk.go",
        "request.go",
        "review.go",
        "service.go",
    ],
    visibility = [
        "//cmd/punkd:all",
        "//internal/api:all",
        "//internal/cli:all",
        "//internal/eval:all",
        "//internal/mcpserver:all",
        "//internal/orgsync:all",
    ],
    deps = [
        "///third_party/go/github.com_google_uuid//:uuid",
        "//internal/domain",
        "//internal/embedder",
        "//internal/store",
    ],
)

go_test(
    name = "service_test",
    srcs = [
        "access_test.go",
        "bulk_test.go",
        "review_test.go",
        "service_property_test.go",
        "service_test.go",
    ],
    deps = [
        ":service",
        "///third_party/go/github.com_google_uuid//:uuid",
        "///third_party/go/pgregory.net_rapid//:rapid",
        "//internal/domain",
        "//internal/embedder",
        "//internal/store/memory",
    ],
)
