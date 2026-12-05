#!/usr/bin/env bash
#
# sync-release.sh — 一键：从上游 Tencent/WeKnora 同步 → 处理冲突 → 发版
#
# 用法:
#   ./scripts/sync-release.sh               # 版本号取仓库根 VERSION 文件
#   ./scripts/sync-release.sh 0.9.2         # 显式指定新版本号（会写入 VERSION）
#   ./scripts/sync-release.sh -y 0.9.2      # 跳过最后的确认提示
#
# 流程:
#   1. 前置检查（在 main 分支、工作区干净、有 upstream remote）
#   2. git fetch upstream && git merge upstream/main
#      —— 若有冲突会停在这里，你手动解决并 commit 后重新运行本脚本即可继续
#   3. 确定版本号 → 写 VERSION / wails.json
#   4. 提交版本变更 → push main → 打 win-v<版本> tag → 触发 GitHub Actions 发版
#
# 说明:
#   - tag 固定为 win-v<版本>，版本号必须与 VERSION 文件一致（发版 workflow 会校验）
#   - 纯数字 x.y.z 才能过 NSIS 的 VIProductVersion（预发布号会被 CI 拦截）
#   - 上游是公开仓库，用 HTTPS fetch 无需鉴权
set -euo pipefail

UPSTREAM_REMOTE="upstream"
UPSTREAM_URL="https://github.com/Tencent/WeKnora.git"
MAIN_BRANCH="main"

info() { printf '\033[1;34m[release]\033[0m %s\n' "$*"; }
die()  { printf '\033[1;31m[release]\033[0m %s\n' "$*" >&2; exit 1; }

# ---------- 解析参数 ----------
CONFIRM=1
VERSION_ARG=""
while [ $# -gt 0 ]; do
  case "$1" in
    -y|--yes) CONFIRM=0; shift ;;
    *) VERSION_ARG="$1"; shift ;;
  esac
done

# ---------- 1. 前置检查 ----------
[ -d .git ] || die "不在 git 仓库根目录"
[ "$(git rev-parse --abbrev-ref HEAD)" = "$MAIN_BRANCH" ] || die "请先切到 $MAIN_BRANCH 分支"
[ -z "$(git status --porcelain)" ] || die "工作区不干净，先 commit 或 stash"

if ! git remote get-url "$UPSTREAM_REMOTE" >/dev/null 2>&1; then
  info "添加 upstream remote: $UPSTREAM_URL"
  git remote add "$UPSTREAM_REMOTE" "$UPSTREAM_URL"
fi

# ---------- 2. 同步上游 ----------
info "fetch $UPSTREAM_REMOTE ..."
git fetch "$UPSTREAM_REMOTE"

info "merge $UPSTREAM_REMOTE/$MAIN_BRANCH -> $MAIN_BRANCH ..."
if ! git merge "$UPSTREAM_REMOTE/$MAIN_BRANCH" --no-edit; then
  cat <<'EOF'
[release] ⚠ 合并有冲突，已停在合并状态。请手动解决：
  1. 编辑冲突文件，然后 git add <冲突文件>
  2. git commit（完成合并提交）
  3. 重新运行本脚本，会自动跳过已完成的合并继续发版
EOF
  exit 1
fi

# ---------- 3. 确定版本号 ----------
if [ -n "$VERSION_ARG" ]; then
  NEW_VERSION="$VERSION_ARG"
  if ! [[ "$NEW_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    die "版本号 $NEW_VERSION 不是纯数字 x.y.z（CI 会拦截），拒绝发版"
  fi
  printf '%s\n' "$NEW_VERSION" > VERSION
  info "版本号由参数指定: $NEW_VERSION"
else
  NEW_VERSION="$(tr -d '\r\n' < VERSION)"
  [ -n "$NEW_VERSION" ] || die "VERSION 文件为空"
  if ! [[ "$NEW_VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    die "VERSION 文件内容 $NEW_VERSION 不是纯数字 x.y.z（CI 会拦截），拒绝发版"
  fi
  info "版本号取自 VERSION: $NEW_VERSION"
fi

TAG="win-v${NEW_VERSION}"

# tag 冲突检查（本地 + 远端）
if git rev-parse -q --verify "refs/tags/$TAG" >/dev/null 2>&1; then
  die "本地已存在 tag $TAG；请换版本号或删除旧 tag"
fi
if git ls-remote --exit-code --tags origin "refs/tags/$TAG" >/dev/null; then
  die "远端已存在 tag $TAG；请换版本号，或用 Actions 手动重跑覆盖"
fi

# ---------- 4. 同步 wails.json（本地构建一致性，CI 里也会 sed 一次） ----------
if [ -f cmd/desktop/wails.json ] && ! grep -qF "\"productVersion\": \"${NEW_VERSION}\"" cmd/desktop/wails.json; then
  sed -i "s/\"productVersion\": \"[^\"]*\"/\"productVersion\": \"${NEW_VERSION}\"/" cmd/desktop/wails.json
fi

# ---------- 5. 提交版本变更 ----------
git add VERSION
[ -f cmd/desktop/wails.json ] && git add cmd/desktop/wails.json
if ! git diff --cached --quiet; then
  git commit -m "chore: bump version to ${NEW_VERSION}"
  info "已提交版本号变更 -> ${NEW_VERSION}"
fi

# ---------- 6. 推送 + 打 tag ----------
# 刷新 origin/main，让“待推送”列表准确（失败不阻断，push 时自然会报错）
git fetch origin "$MAIN_BRANCH" >/dev/null 2>&1 || true

info "待推送的提交:"
git log --oneline "origin/$MAIN_BRANCH..HEAD" | sed 's/^/  /' || true

if [ "$CONFIRM" = "1" ]; then
  read -r -p "[release] 确认推送 $MAIN_BRANCH 并打 tag $TAG？(y/N) " ans || die "已取消"
  case "$ans" in
    y|Y|yes|YES) ;;
    *) die "已取消" ;;
  esac
fi

info "push $MAIN_BRANCH ..."
git push origin "$MAIN_BRANCH"

info "打 tag $TAG 并推送 ..."
git tag "$TAG"
git push origin "$TAG"

info "完成！已触发发版。查看: https://github.com/livvol/WeKnora/actions (Release Windows builds)"
