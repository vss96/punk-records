go_library(
    name = "postgres",
    srcs = [
        "embeddings.go",
        "keys.go",
        "migrate.go",
        "org.go",
        "postgres.go",
    ],
    visibility = ["//cmd/punkd:all"],
    deps = [
        "///third_party/go/github.com_google_uuid//:uuid",
        "///third_party/go/github.com_jackc_pgx_v5//:v5",
        "///third_party/go/github.com_jackc_pgx_v5//pgconn",
        "///third_party/go/github.com_jackc_pgx_v5//pgxpool",
        "///third_party/go/github.com_pgvector_pgvector-go//:pgvector-go",
        "///third_party/go/github.com_pgvector_pgvector-go_pgx//:pgx",
        "//internal/domain",
        "//internal/store",
        "//migrations",
    ],
)

go_test(
    name = "postgres_test",
    srcs = [
        "migrate_test.go",
        "postgres_integration_test.go",
        "postgres_test.go",
    ],
    env = {"TEST_DATABASE_URL": CONFIG.TEST_DATABASE_URL},
    deps = [
        ":postgres",
        "///third_party/go/github.com_google_uuid//:uuid",
        "///third_party/go/github.com_jackc_pgx_v5//:v5",
        "//internal/domain",
        "//internal/store",
        "//internal/store/storetest",
    ],
)
