#!/usr/bin/env bash
# easy-stock Web 测试/部署栈一键启停脚本：Electron/Xvfb 东财桥接 + Go 后端 + Vite 静态前端预览。
#
# 用法：
#   scripts/web-stack.sh start   [--env-file PATH] [--no-bridge] [--no-frontend] [--build]
#   scripts/web-stack.sh stop
#   scripts/web-stack.sh restart [同 start 选项]
#   scripts/web-stack.sh status
#   scripts/web-stack.sh logs [bridge|backend|frontend]
#
# 默认优先使用项目内 tmp/easy-stock.env（存在时），其次 /etc/easy-stock.env；
# 可用 --env-file 或 A_STOCK_STACK_ENV 指定。
# 前端默认监听 0.0.0.0:20073（A_STOCK_FRONTEND_HOST / A_STOCK_FRONTEND_PORT 可覆盖），
# 后端默认监听 127.0.0.1:20081（A_STOCK_ADDR 可覆盖）。
set -Eeuo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
RUNTIME_DIR="${A_STOCK_STACK_RUNTIME:-${ROOT_DIR}/.runtime/web-stack}"
PID_DIR="${RUNTIME_DIR}/pids"
LOG_DIR="${RUNTIME_DIR}/logs"
TMP_DIR="${RUNTIME_DIR}/tmp"

BACKEND_BIN="${A_STOCK_BACKEND_BIN:-${ROOT_DIR}/desktop/bin/easy-stock-backend}"
FRONTEND_DIST="${ROOT_DIR}/frontend/dist/index.html"
NO_BRIDGE=0
NO_FRONTEND=0
FORCE_BUILD=0
ENV_FILE="${A_STOCK_STACK_ENV:-}"

usage() {
  sed -n '2,17p' "$0" | sed 's/^# \{0,1\}//'
}

log() {
  printf '[web-stack] %s\n' "$*"
}

die() {
  printf '[web-stack] 错误: %s\n' "$*" >&2
  exit 1
}

# 兼容 ssh 非交互 shell 没把 go 放进 PATH 的情况。
if ! command -v go >/dev/null 2>&1 && [[ -x /home/pi/soft/go/bin/go ]]; then
  export PATH="/home/pi/soft/go/bin:${PATH}"
fi

parse_start_options() {
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --env-file)
        [[ $# -ge 2 ]] || die "--env-file 需要路径"
        ENV_FILE="$2"
        shift 2
        ;;
      --env-file=*)
        ENV_FILE="${1#--env-file=}"
        shift
        ;;
      --no-bridge)
        NO_BRIDGE=1
        shift
        ;;
      --no-frontend)
        NO_FRONTEND=1
        shift
        ;;
      --build)
        FORCE_BUILD=1
        shift
        ;;
      -h|--help)
        usage
        exit 0
        ;;
      *)
        die "未知参数: $1"
        ;;
    esac
  done
}

load_env() {
  # 本地开发优先读取项目内 tmp/easy-stock.env；其次是系统级 /etc/easy-stock.env。
  if [[ -z "${ENV_FILE}" && -f "${ROOT_DIR}/tmp/easy-stock.env" ]]; then
    ENV_FILE="${ROOT_DIR}/tmp/easy-stock.env"
  fi
  if [[ -z "${ENV_FILE}" && -f /etc/easy-stock.env ]]; then
    ENV_FILE=/etc/easy-stock.env
  fi
  if [[ -n "${ENV_FILE}" ]]; then
    [[ -f "${ENV_FILE}" ]] || die "环境文件不存在: ${ENV_FILE}"
    set -a
    # shellcheck disable=SC1090
    source "${ENV_FILE}"
    set +a
    log "已加载环境文件: ${ENV_FILE}"
  fi
}

prepare_paths() {
  mkdir -p "${PID_DIR}" "${LOG_DIR}" "${TMP_DIR}"
}

prepare_config() {
  local backend_addr="${A_STOCK_ADDR:-127.0.0.1:20081}"
  export A_STOCK_ADDR="${backend_addr}"
  BACKEND_PORT="${backend_addr##*:}"
  BACKEND_CHECK_HOST="${backend_addr%:*}"
  if [[ "${BACKEND_CHECK_HOST}" == "0.0.0.0" || "${BACKEND_CHECK_HOST}" == "::" || -z "${BACKEND_CHECK_HOST}" ]]; then
    BACKEND_CHECK_HOST=127.0.0.1
  fi

  export A_STOCK_FRONTEND_HOST="${A_STOCK_FRONTEND_HOST:-0.0.0.0}"
  export A_STOCK_FRONTEND_PORT="${A_STOCK_FRONTEND_PORT:-20073}"
  FRONTEND_CHECK_HOST="${A_STOCK_FRONTEND_HOST}"
  if [[ "${FRONTEND_CHECK_HOST}" == "0.0.0.0" || "${FRONTEND_CHECK_HOST}" == "::" ]]; then
    FRONTEND_CHECK_HOST=127.0.0.1
  fi
  export VITE_A_STOCK_BACKEND_PROXY_TARGET="${VITE_A_STOCK_BACKEND_PROXY_TARGET:-http://${BACKEND_CHECK_HOST}:${BACKEND_PORT}}"

  PUSH2_PORT="${A_STOCK_EASTMONEY_PUSH2_BRIDGE_PORT:-20091}"
  SESSION_PORT="${A_STOCK_EASTMONEY_SESSION_BRIDGE_PORT:-20092}"
  if [[ "${NO_BRIDGE}" == "1" ]]; then
    unset A_STOCK_EASTMONEY_PUSH2_BRIDGE_URL A_STOCK_EASTMONEY_PUSH2_BRIDGE_TOKEN
    unset A_STOCK_EASTMONEY_SESSION_BRIDGE_URL A_STOCK_EASTMONEY_SESSION_BRIDGE_TOKEN
  else
    export A_STOCK_EASTMONEY_PUSH2_BRIDGE_PORT="${PUSH2_PORT}"
    export A_STOCK_EASTMONEY_SESSION_BRIDGE_PORT="${SESSION_PORT}"
    export A_STOCK_EASTMONEY_PUSH2_BRIDGE_URL="${A_STOCK_EASTMONEY_PUSH2_BRIDGE_URL:-http://127.0.0.1:${PUSH2_PORT}}"
    export A_STOCK_EASTMONEY_SESSION_BRIDGE_URL="${A_STOCK_EASTMONEY_SESSION_BRIDGE_URL:-http://127.0.0.1:${SESSION_PORT}}"
    export A_STOCK_EASTMONEY_PUSH2_BRIDGE_TOKEN="${A_STOCK_EASTMONEY_PUSH2_BRIDGE_TOKEN:-}"
    export A_STOCK_EASTMONEY_SESSION_BRIDGE_TOKEN="${A_STOCK_EASTMONEY_SESSION_BRIDGE_TOKEN:-}"
  fi
  export TMPDIR="${TMP_DIR}"
}

pid_file() {
  printf '%s/%s.pid' "${PID_DIR}" "$1"
}

log_file() {
  printf '%s/%s.log' "${LOG_DIR}" "$1"
}

pid_alive() {
  local file
  file="$(pid_file "$1")"
  [[ -f "${file}" ]] || return 1
  local pid
  pid="$(cat "${file}" 2>/dev/null || true)"
  [[ -n "${pid}" ]] && kill -0 "${pid}" 2>/dev/null
}

port_listening() {
  local port="$1"
  if command -v ss >/dev/null 2>&1; then
    ss -ltn 2>/dev/null | awk '{print $4}' | grep -Eq "[:.]${port}$"
  else
    curl --noproxy '*' -s -o /dev/null --max-time 1 "http://127.0.0.1:${port}/" 2>/dev/null
  fi
}

wait_http() {
  local name="$1" url="$2" token="${3:-}"
  local i
  for ((i = 0; i < 80; i++)); do
    if [[ -n "${token}" ]]; then
      if curl --noproxy '*' -fsS --max-time 2 -H "X-A-Stock-Browser-Token: ${token}" "${url}" >/dev/null 2>&1; then
        return 0
      fi
    else
      if curl --noproxy '*' -fsS --max-time 2 "${url}" >/dev/null 2>&1; then
        return 0
      fi
    fi
    if ! pid_alive "${name}"; then
      return 1
    fi
    sleep 0.25
  done
  return 1
}

start_bg() {
  local name="$1"
  shift
  local logfile
  logfile="$(log_file "${name}")"
  if pid_alive "${name}"; then
    log "${name} 已在运行 (pid=$(cat "$(pid_file "${name}")"))，跳过"
    return 0
  fi
  # 清理陈旧 pid 文件
  rm -f "$(pid_file "${name}")"
  log "启动 ${name}，日志: ${logfile}"
  setsid "$@" >>"${logfile}" 2>&1 < /dev/null &
  echo $! >"$(pid_file "${name}")"
}

stop_component() {
  local name="$1"
  local file pid
  file="$(pid_file "${name}")"
  [[ -f "${file}" ]] || return 0
  pid="$(cat "${file}" 2>/dev/null || true)"
  rm -f "${file}"
  [[ -n "${pid}" ]] || return 0
  if ! kill -0 "${pid}" 2>/dev/null; then
    log "${name} 已停止"
    return 0
  fi
  log "停止 ${name} (pid=${pid})"
  # 以 setsid 启动，pid 即进程组号：连同 Electron/Xvfb 子进程一起结束。
  kill -TERM -- "-${pid}" 2>/dev/null || kill -TERM "${pid}" 2>/dev/null || true
  local i
  for ((i = 0; i < 40; i++)); do
    if ! kill -0 "${pid}" 2>/dev/null; then
      return 0
    fi
    sleep 0.25
  done
  kill -KILL -- "-${pid}" 2>/dev/null || kill -KILL "${pid}" 2>/dev/null || true
}

build_if_needed() {
  if [[ "${FORCE_BUILD}" == "1" || ! -x "${BACKEND_BIN}" ]]; then
    log "构建后端..."
    (cd "${ROOT_DIR}" && npm run build:backend)
  fi
  if [[ "${NO_FRONTEND}" != "1" ]]; then
    if [[ "${FORCE_BUILD}" == "1" || ! -f "${FRONTEND_DIST}" ]]; then
      log "构建前端..."
      (cd "${ROOT_DIR}" && npm run build:frontend)
    fi
  fi
}

start_bridge() {
  if [[ "${NO_BRIDGE}" == "1" ]]; then
    log "跳过东财桥接 (--no-bridge)"
    return 0
  fi
  [[ -n "${A_STOCK_EASTMONEY_PUSH2_BRIDGE_TOKEN:-}" ]] || die "缺少 A_STOCK_EASTMONEY_PUSH2_BRIDGE_TOKEN（可用 --env-file 指定环境文件，或加 --no-bridge）"
  [[ -n "${A_STOCK_EASTMONEY_SESSION_BRIDGE_TOKEN:-}" ]] || die "缺少 A_STOCK_EASTMONEY_SESSION_BRIDGE_TOKEN（可用 --env-file 指定环境文件，或加 --no-bridge）"
  if port_listening "${PUSH2_PORT}" || port_listening "${SESSION_PORT}"; then
    die "桥接端口 ${PUSH2_PORT}/${SESSION_PORT} 已被占用，请先停止已有桥接或设置其他端口"
  fi
  start_bg bridge \
    xvfb-run -a -s "-screen 0 1280x1024x24" \
    "${ROOT_DIR}/node_modules/.bin/electron" \
    "${ROOT_DIR}/desktop/eastmoney-bridge-service.cjs"
  if ! wait_http bridge "http://127.0.0.1:${PUSH2_PORT}/health" "${A_STOCK_EASTMONEY_PUSH2_BRIDGE_TOKEN}"; then
    log "桥接启动失败，最近日志："
    tail -n 60 "$(log_file bridge)" || true
    stop_component bridge
    die "东财桥接健康检查失败"
  fi
  if ! wait_http bridge "http://127.0.0.1:${SESSION_PORT}/health" "${A_STOCK_EASTMONEY_SESSION_BRIDGE_TOKEN}"; then
    log "会话桥启动失败，最近日志："
    tail -n 60 "$(log_file bridge)" || true
    stop_component bridge
    die "东财会话桥健康检查失败"
  fi
  log "东财桥接已就绪 (push2=${PUSH2_PORT}, session=${SESSION_PORT})"
}

start_backend() {
  if port_listening "${BACKEND_PORT}"; then
    die "后端端口 ${BACKEND_PORT} 已被占用，请先停止已有后端"
  fi
  start_bg backend "${BACKEND_BIN}"
  if ! wait_http backend "http://${BACKEND_CHECK_HOST}:${BACKEND_PORT}/api/health"; then
    log "后端启动失败，最近日志："
    tail -n 80 "$(log_file backend)" || true
    stop_component backend
    die "后端健康检查失败"
  fi
  log "后端已就绪: http://${BACKEND_CHECK_HOST}:${BACKEND_PORT}"
}

start_frontend() {
  if [[ "${NO_FRONTEND}" == "1" ]]; then
    log "跳过前端 (--no-frontend)"
    return 0
  fi
  if port_listening "${A_STOCK_FRONTEND_PORT}"; then
    die "前端端口 ${A_STOCK_FRONTEND_PORT} 已被占用，请先停止已有前端"
  fi
  start_bg frontend \
    bash -c 'cd "$1" && exec "$2" preview --host "$3" --port "$4" --strictPort' _ \
    "${ROOT_DIR}/frontend" "${ROOT_DIR}/node_modules/.bin/vite" \
    "${A_STOCK_FRONTEND_HOST}" "${A_STOCK_FRONTEND_PORT}"
  if ! wait_http frontend "http://${FRONTEND_CHECK_HOST}:${A_STOCK_FRONTEND_PORT}/"; then
    log "前端启动失败，最近日志："
    tail -n 60 "$(log_file frontend)" || true
    stop_component frontend
    die "前端健康检查失败"
  fi
  log "前端已就绪: http://${A_STOCK_FRONTEND_HOST}:${A_STOCK_FRONTEND_PORT}"
}

cmd_start() {
  parse_start_options "$@"
  load_env
  prepare_paths
  prepare_config
  build_if_needed
  start_bridge
  start_backend
  start_frontend
  log "全部启动完成。停止请执行: scripts/web-stack.sh stop"
  if [[ "${NO_FRONTEND}" != "1" ]]; then
    log "浏览器访问: http://<服务器IP>:${A_STOCK_FRONTEND_PORT} （本机: http://127.0.0.1:${A_STOCK_FRONTEND_PORT}）"
  fi
}

cmd_stop() {
  prepare_paths
  stop_component frontend
  stop_component backend
  stop_component bridge
  log "全部停止完成"
}

cmd_restart() {
  parse_start_options "$@"
  cmd_stop
  cmd_start "$@"
}

cmd_status() {
  parse_start_options "$@"
  prepare_paths
  load_env
  prepare_config
  local rc=0
  for name in bridge backend frontend; do
    if [[ "${name}" == "bridge" && "${NO_BRIDGE}" == "1" ]]; then
      log "bridge: 已跳过 (--no-bridge)"
      continue
    fi
    if [[ "${name}" == "frontend" && "${NO_FRONTEND}" == "1" ]]; then
      log "frontend: 已跳过 (--no-frontend)"
      continue
    fi
    if pid_alive "${name}"; then
      log "${name}: 运行中 (pid=$(cat "$(pid_file "${name}")"), log=$(log_file "${name}"))"
    else
      log "${name}: 未运行"
      rc=1
    fi
  done
  if [[ "${NO_BRIDGE}" != "1" && -n "${A_STOCK_EASTMONEY_PUSH2_BRIDGE_TOKEN:-}" && -n "${A_STOCK_EASTMONEY_SESSION_BRIDGE_TOKEN:-}" ]]; then
    for spec in "push2:${PUSH2_PORT}:${A_STOCK_EASTMONEY_PUSH2_BRIDGE_TOKEN}" "session:${SESSION_PORT}:${A_STOCK_EASTMONEY_SESSION_BRIDGE_TOKEN}"; do
      IFS=: read -r label port token <<<"${spec}"
      if curl --noproxy '*' -fsS --max-time 2 -H "X-A-Stock-Browser-Token: ${token}" "http://127.0.0.1:${port}/health" >/dev/null 2>&1; then
        log "${label} health: ok (${port})"
      else
        log "${label} health: 不可用 (${port})"
        rc=1
      fi
    done
  fi
  if curl --noproxy '*' -fsS --max-time 2 "http://${BACKEND_CHECK_HOST}:${BACKEND_PORT}/api/health" >/dev/null 2>&1; then
    log "backend health: ok"
  else
    log "backend health: 不可用"
    rc=1
  fi
  if [[ "${NO_FRONTEND}" != "1" ]]; then
    if curl --noproxy '*' -fsS --max-time 2 "http://${FRONTEND_CHECK_HOST}:${A_STOCK_FRONTEND_PORT}/" >/dev/null 2>&1; then
      log "frontend http: ok"
    else
      log "frontend http: 不可用"
      rc=1
    fi
  fi
  return "${rc}"
}

cmd_logs() {
  local name="${1:-}"
  if [[ -n "${name}" ]]; then
    [[ -f "$(log_file "${name}")" ]] || die "日志不存在: $(log_file "${name}")"
    tail -n 100 -f "$(log_file "${name}")"
  else
    log "日志目录: ${LOG_DIR}"
    ls -l "${LOG_DIR}"
  fi
}

main() {
  local cmd="${1:-}"
  [[ -n "${cmd}" ]] || { usage; exit 1; }
  shift || true
  case "${cmd}" in
    start) cmd_start "$@" ;;
    stop) cmd_stop ;;
    restart) cmd_restart "$@" ;;
    status) cmd_status "$@" ;;
    logs) cmd_logs "$@" ;;
    -h|--help|help) usage ;;
    *) die "未知命令: ${cmd}" ;;
  esac
}

main "$@"
