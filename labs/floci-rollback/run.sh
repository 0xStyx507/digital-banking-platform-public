#!/usr/bin/env bash
set -euo pipefail

cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.."
for dep in docker git openssl jq timeout; do
  command -v "$dep" >/dev/null || { echo "Missing dependency: $dep" >&2; exit 1; }
done

project="bank-floci-$(openssl rand -hex 8)"
good="$project:known-good"
candidate="$project:candidate"
export BANK_LAB_IMAGE="$good" BANK_LAB_MEMORY=off

compose() {
  docker compose --env-file /dev/null --project-name "$project" -f labs/floci-rollback/compose.yml "$@"
}
cleanup() {
  local code=$? image
  trap - EXIT
  compose down --volumes --timeout 10 || code=1
  for image in "$candidate" "$good"; do
    if docker image inspect "$image" >/dev/null 2>&1; then
      docker image rm "$image" >/dev/null || code=1
    fi
  done
  exit "$code"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# Prevent host exposure and mount nothing except the emulator's named volume.
compose config --format json | jq -e '
  .networks.default.internal == true
  and all(.services[];
    ((.ports // []) | length == 0)
    and (.network_mode // "" | . != "host")
    and (.privileged != true)
    and all((.volumes // [])[]; .type == "volume" and ((.source // "") != ""))
  )
' >/dev/null
compose pull floci
for image in "$good" "$candidate"; do
  git archive HEAD go.mod main.go web labs/floci-rollback/Dockerfile |
    docker build -f labs/floci-rollback/Dockerfile --label "org.banking.lab=${image##*:}" --tag "$image" -
done
good_id="$(docker image inspect --format '{{.Id}}' "$good")"
candidate_id="$(docker image inspect --format '{{.Id}}' "$candidate")"
[[ "$good_id" != "$candidate_id" ]]

bank() {
  local path="$1"; shift
  compose exec -T banking curl -fsS --noproxy '*' --max-time 8 "$@" "http://127.0.0.1:8080$path"
}

fresh() {
  bank /api/ledger | jq -e '
    .history == []
    and ((.accounts | map({key:.id,value:.balanceCents}) | from_entries) == {checking:1000,savings:0})
  ' >/dev/null
}

transfer_twice() {
  local key="$1" body='{"from":"checking","to":"savings","cents":250}'
  local first replay
  first="$(bank /api/transfers -H 'Content-Type: application/json' -H "Idempotency-Key: $key" --data-binary "$body" -w $'\n%{http_code}')"
  replay="$(bank /api/transfers -H 'Content-Type: application/json' -H "Idempotency-Key: $key" --data-binary "$body" -w $'\n%{http_code}')"
  [[ "${first##*$'\n'}" == 201 && "${replay##*$'\n'}" == 200 ]]
  first="${first%$'\n'*}"
  replay="${replay%$'\n'*}"
  jq -en --argjson a "$first" --argjson b "$replay" '
    ($a.replayed == false) and ($b.replayed == true)
    and ($a.transfer.id | length > 0)
    and ($a.transfer == $b.transfer)
    and ($a.transfer.entries == [{account:"checking",deltaCents:-250},{account:"savings",deltaCents:250}])
  ' >/dev/null
  bank /api/ledger | jq -e --argjson first "$first" '
    (.history == [$first.transfer])
    and ((.accounts | map({key:.id,value:.balanceCents}) | from_entries) == {checking:750,savings:250})
  ' >/dev/null
}

logs() {
  compose exec -T floci curl -fsS --noproxy '*' --max-time 10 \
    --aws-sigv4 aws:amz:us-east-1:logs --user test:test \
    -H 'Content-Type: application/x-amz-json-1.1' -H "X-Amz-Target: Logs_20140328.$1" \
    --data-binary "$2" http://127.0.0.1:4566/
}
group='/digital-banking-platform-public/lab'
stream="$(jq -cn --arg group "$group" --arg stream "$project" '{logGroupName:$group,logStreamName:$stream}')"
mark() {
  local phase="$1" id="$2" message payload
  message="$(jq -cn --arg phase "$phase" --arg id "$id" '{phase:$phase,imageId:$id}')"
  payload="$(jq --arg message "$message" --argjson stamp "$(($(date +%s) * 1000))" \
    '. + {logEvents:[{message:$message,timestamp:$stamp}]}' <<< "$stream")"
  logs PutLogEvents "$payload" | jq -e '(.rejectedLogEventsInfo // {}) == {}' >/dev/null
}
container() { compose ps --all --quiet banking; }
image_id() { docker inspect --format '{{.Image}}' "$(container)"; }

compose up -d --wait --wait-timeout 120
baseline="$(container)"
emulator="$(compose ps --quiet floci)"
[[ -n "$emulator" && "$(image_id)" == "$good_id" ]]
home="$(bank /)"
grep -qi 'fictici' <<< "$home"
fresh
transfer_twice floci-baseline
echo "PASS baseline: real localhost UI and ledger HTTP; one synthetic debit and credit, no duplicate"
logs CreateLogGroup "$(jq -cn --arg group "$group" '{logGroupName:$group}')" >/dev/null
logs CreateLogStream "$stream" >/dev/null
mark baseline-ready "$good_id"

export BANK_LAB_IMAGE="$candidate" BANK_LAB_MEMORY=invalid-lab-limit
compose up -d --no-deps --force-recreate banking
failed="$(container)"
[[ "$failed" != "$baseline" && "$(image_id)" == "$candidate_id" ]]
# Go rejects malformed GOMEMLIMIT before main; assert the specific diagnostic.
exit_code="$(timeout 30 docker wait "$failed")"
[[ "$exit_code" != 0 ]]
compose logs --no-color --no-log-prefix banking | grep -F 'malformed GOMEMLIMIT' >/dev/null
if bank /api/ledger >/dev/null 2>&1; then
  echo 'Candidate unexpectedly served the ledger' >&2; exit 1
fi
echo "PASS candidate: Go runtime rejected synthetic invalid configuration, no readiness"
mark candidate-failed "$candidate_id"

export BANK_LAB_IMAGE="$good" BANK_LAB_MEMORY=off
compose up -d --no-deps --force-recreate --wait --wait-timeout 60 banking
[[ "$(container)" != "$failed" && "$(image_id)" == "$good_id" ]]
[[ "$(compose ps --quiet floci)" == "$emulator" ]]
fresh
transfer_twice floci-baseline
echo "PASS rollback: exact prior image restored, ledger and keys reset as expected; new session supports idempotent retry"
mark rollback-ready "$good_id"
logs GetLogEvents "$(jq '. + {startFromHead:true}' <<< "$stream")" |
  jq -e --arg good "$good_id" --arg bad "$candidate_id" '
    (.events | map(.message | fromjson) | sort_by(.phase)) == [
      {phase:"baseline-ready",imageId:$good},
      {phase:"candidate-failed",imageId:$bad},
      {phase:"rollback-ready",imageId:$good}
    ]
  ' >/dev/null
echo "PASS Floci CloudWatch Logs: all three synthetic release markers read back"
