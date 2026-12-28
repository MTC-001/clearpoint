#!/usr/bin/env bash
# Generate x/orderbook proto Go code with plugin versions locked to go.mod.
# Locked versions (must match go.mod):
#   protoc-gen-gocosmos        github.com/cosmos/gogoproto v1.7.2
#   protoc-gen-grpc-gateway    github.com/grpc-ecosystem/grpc-gateway v1.16.0
# Usage:
#   PROTOC=/path/to/protoc.exe GEN_PLUGINS_DIR=/path/to/plugins \
#   SDK_MOD_DIR=/path/to/cosmos-sdk@v0.55.2 \
#   GOGO_PROTO_DIR=/path/to/gogoproto@v1.7.2 \
#   GOGO_GOOGLEAPIS_DIR=/path/to/googleapis@v1.4.1 \
#   COSMOS_PROTO_DIR=/path/to/cosmos-proto@v1.0.0-beta.5 \
#   ./scripts/gen-proto.sh
set -euo pipefail
cd "$(dirname "$0")/.."

to_win() {
  if command -v cygpath >/dev/null 2>&1; then cygpath -m "$1"; else echo "$1"; fi
}

PROTOC="${PROTOC:-protoc}"
if [ -n "${GEN_PLUGINS_DIR:-}" ]; then
  # MSYS PATH needs POSIX form (e.g. /c/Users/...) for correct Windows PATH conversion
  export PATH="$GEN_PLUGINS_DIR:$PATH"
fi
: "${SDK_MOD_DIR:?set SDK_MOD_DIR to extracted github.com/cosmos/cosmos-sdk@v0.55.2}"
: "${GOGO_PROTO_DIR:?set GOGO_PROTO_DIR to extracted github.com/cosmos/gogoproto@v1.7.2}"
: "${GOGO_GOOGLEAPIS_DIR:?set GOGO_GOOGLEAPIS_DIR to extracted github.com/gogo/googleapis@v1.4.1}"
: "${COSMOS_PROTO_DIR:?set COSMOS_PROTO_DIR to extracted github.com/cosmos/cosmos-proto@v1.0.0-beta.5}"

OUT="build/proto-out"
rm -rf "$OUT"
mkdir -p "$OUT/orderbook/v1"

M_OPTS="Mgoogle/protobuf/any.proto=github.com/cosmos/gogoproto/types/any"
M_OPTS="$M_OPTS,Mgoogle/api/annotations.proto=google.golang.org/genproto/googleapis/api/annotations"
M_OPTS="$M_OPTS,Mgoogle/api/http.proto=google.golang.org/genproto/googleapis/api/http"
M_OPTS="$M_OPTS,Mcosmos_proto/cosmos.proto=github.com/cosmos/cosmos-proto"
M_OPTS="$M_OPTS,Mcosmos/msg/v1/msg.proto=github.com/cosmos/cosmos-sdk/types/msgservice"
M_OPTS="$M_OPTS,Mcosmos/base/query/v1beta1/pagination.proto=github.com/cosmos/cosmos-sdk/types/query"
M_OPTS="$M_OPTS,Mcosmos/query/v1/query.proto=github.com/cosmos/cosmos-sdk/types/query"

INCLUDES=(-I "$(to_win proto)" -I "$(to_win "$SDK_MOD_DIR/proto")" -I "$(to_win "$GOGO_PROTO_DIR")" -I "$(to_win "$GOGO_GOOGLEAPIS_DIR")" -I "$(to_win "$COSMOS_PROTO_DIR/proto")" -I "$(to_win "${PROTOC_INCLUDE:-C:/Users/86181/tools/protoc/include}")")
WIN_OUT="$(to_win "$OUT")"

"$PROTOC" "${INCLUDES[@]}" \
  --gocosmos_out="plugins=grpc,$M_OPTS,paths=source_relative:$WIN_OUT" \
  "$(to_win proto/orderbook/v1/orderbook.proto)" "$(to_win proto/orderbook/v1/tx.proto)" "$(to_win proto/orderbook/v1/query.proto)"

"$PROTOC" "${INCLUDES[@]}" \
  --grpc-gateway_out="logtostderr=true,allow_colon_final_segments=true,paths=source_relative,Mgoogle/api/annotations.proto=google.golang.org/genproto/googleapis/api/annotations:$WIN_OUT" \
  "$(to_win proto/orderbook/v1/query.proto)"

cp "$OUT/orderbook/v1/"*.go x/orderbook/types/
echo "generated proto Go files into x/orderbook/types/:"
ls -1 x/orderbook/types/*.pb.go
