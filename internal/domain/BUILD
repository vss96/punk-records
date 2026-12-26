go_library(
    name = "domain",
    srcs = [
        "bulk.go",
        "embedding.go",
        "errors.go",
        "fact.go",
        "key.go",
        "org.go",
        "scope.go",
        "secret.go",
        "source.go",
    ],
    visibility = [
        "//e2e:all",
        "//internal/api:all",
        "//internal/cli:all",
        "//internal/config:all",
        "//internal/embedder:all",
        "//internal/eval:all",
        "//internal/mcpserver:all",
        "//internal/orgsync:all",
        "//internal/service:all",
        "//internal/store:all",
        "//internal/store/memory:all",
        "//internal/store/postgres:all",
        "//internal/store/storetest:all",
    ],
    deps = ["///third_party/go/github.com_google_uuid//:uuid"],
)

go_test(
    name = "domain_test",
    srcs = [
        "embedding_test.go",
        "fact_test.go",
        "generators_test.go",
        "key_test.go",
        "org_test.go",
        "scope_test.go",
        "secret_test.go",
        "source_test.go",
    ],
    deps = [
        ":domain",
        "///third_party/go/github.com_google_uuid//:uuid",
        "///third_party/go/pgregory.net_rapid//:rapid",
    ],
)
