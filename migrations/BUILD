go_library(
    name = "migrations",
    srcs = ["embed.go"],
    resources = glob(["*.sql"]),
    visibility = ["//internal/store/postgres:all"],
)
