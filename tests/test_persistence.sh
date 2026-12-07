#!/bin/sh
set -eu

cd "$(dirname "$0")/.."
test_project="jobbot-persistence-$(date +%s)-$$"

compose_test() {
    JOBBOT_MODE=demo-offline docker compose -p "$test_project" "$@"
}

cleanup() {
    compose_test down --volumes >/dev/null 2>&1 || true
    docker image rm "$test_project-bot:local" "$test_project-collector:local" >/dev/null 2>&1 || true
}
trap cleanup EXIT

count_demo() {
    compose_test exec -T db psql -U jobbot -d jobbot -Atc \
        "SELECT count(*) FROM vacancies WHERE source_code = 'demo'"
}

compose_test build migrate collector
compose_test run --rm collector --once
before=$(count_demo)
test "$before" = 14

compose_test restart db
compose_test up -d --wait db
after=$(count_demo)
test "$after" = "$before"

compose_test run --rm collector --once
after_repeat=$(count_demo)
test "$after_repeat" = "$before"

printf 'T14: before restart=%s, after restart=%s, after repeat collection=%s\n' \
    "$before" "$after" "$after_repeat"
