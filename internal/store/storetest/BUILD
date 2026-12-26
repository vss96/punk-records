go_library(
    name = "storetest",
    srcs = [
        "embeddings_contract.go",
        "keys_contract.go",
        "model.go",
        "org_contract.go",
        "review_contract.go",
        "storetest.go",
    ],
    visibility = [
        "//internal/store/memory:all",
        "//internal/store/postgres:all",
    ],
    deps = [
        "///third_party/go/github.com_google_uuid//:uuid",
        "///third_party/go/pgregory.net_rapid//:rapid",
        "//internal/domain",
        "//internal/store",
    ],
)
