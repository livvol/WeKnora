#!/usr/bin/env python3
"""从上游 Tencent/WeKnora 同步 -> 处理冲突 -> 发版（一键）。

用法:
  python scripts/sync-release.py            # 版本号取仓库根 VERSION 文件
  python scripts/sync-release.py 0.9.2      # 显式指定版本号（写入 VERSION）
  python scripts/sync-release.py -y 0.9.2   # 跳过最后的确认提示

流程:
  1. 前置检查（在 main 分支、工作区干净、有 upstream remote）
  2. git fetch upstream && git merge upstream/main
     —— 若有冲突会停在这里，你手动解决并 commit 后重新运行本脚本即可继续
  3. 确定版本号 -> 写 VERSION / wails.json
  4. 提交版本变更 -> push main -> 打 win-v<版本> tag -> 触发 GitHub Actions 发版
"""
import argparse
import os
import re
import subprocess
import sys

UPSTREAM_REMOTE = "upstream"
UPSTREAM_URL = "https://github.com/Tencent/WeKnora.git"
MAIN_BRANCH = "main"
VERSION_RE = re.compile(r"^\d+\.\d+\.\d+$")

_COLOR = sys.stdout.isatty()


def _c(code, s):
    return f"\033[{code}m{s}\033[0m" if _COLOR else s


def info(msg):
    print(f"{_c('1;34', '[release]')} {msg}")


def die(msg):
    print(f"{_c('1;31', '[release]')} {msg}", file=sys.stderr)
    sys.exit(1)


def git(*args, capture=False, quiet=False, check=False):
    """Run a git command.

    capture=True  -> return CompletedProcess with captured text output.
    quiet=True    -> swallow stdout/stderr (still return the process).
    Otherwise      -> inherit the terminal so git's own output shows.
    """
    cmd = ["git", *args]
    try:
        if quiet:
            return subprocess.run(cmd, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=check)
        if capture:
            return subprocess.run(cmd, capture_output=True, text=True, check=check)
        return subprocess.run(cmd, check=check)
    except subprocess.CalledProcessError as exc:
        die(f"命令失败（exit {exc.returncode}）: {' '.join(cmd)}")


def conflict_help():
    print(
        "[release] \u26a0 合并有冲突，已停在合并状态。请手动解决：\n"
        "  1. 编辑冲突文件，然后 git add <冲突文件>\n"
        "  2. git commit（完成合并提交）\n"
        "  3. 重新运行本脚本，会自动跳过已完成的合并继续发版"
    )


def main():
    parser = argparse.ArgumentParser(description="同步上游并触发 Windows 发版")
    parser.add_argument("version", nargs="?", default="", help="显式版本号，如 0.9.2")
    parser.add_argument("-y", "--yes", action="store_true", help="跳过最后的确认提示")
    args = parser.parse_args()

    # ---------- 1. 前置检查 ----------
    if not os.path.isdir(".git"):
        die("不在 git 仓库根目录")
    if git("rev-parse", "--abbrev-ref", "HEAD", capture=True).stdout.strip() != MAIN_BRANCH:
        die(f"请先切到 {MAIN_BRANCH} 分支")
    if git("status", "--porcelain", capture=True).stdout.strip():
        die("工作区不干净，先 commit 或 stash")

    if git("remote", "get-url", UPSTREAM_REMOTE, capture=True, quiet=True).returncode != 0:
        info(f"添加 upstream remote: {UPSTREAM_URL}")
        git("remote", "add", UPSTREAM_REMOTE, UPSTREAM_URL, check=True)

    # ---------- 2. 同步上游 ----------
    info(f"fetch {UPSTREAM_REMOTE} ...")
    git("fetch", UPSTREAM_REMOTE, check=True)

    info(f"merge {UPSTREAM_REMOTE}/{MAIN_BRANCH} -> {MAIN_BRANCH} ...")
    if git("merge", f"{UPSTREAM_REMOTE}/{MAIN_BRANCH}", "--no-edit").returncode != 0:
        conflict_help()
        sys.exit(1)

    # ---------- 3. 确定版本号 ----------
    if args.version:
        new_version = args.version
        if not VERSION_RE.match(new_version):
            die(f"版本号 {new_version} 不是纯数字 x.y.z（CI 会拦截），拒绝发版")
        with open("VERSION", "w", encoding="utf-8", newline="\n") as f:
            f.write(new_version + "\n")
        info(f"版本号由参数指定: {new_version}")
    else:
        with open("VERSION", encoding="utf-8") as f:
            new_version = f.read().strip()
        if not new_version:
            die("VERSION 文件为空")
        if not VERSION_RE.match(new_version):
            die(f"VERSION 文件内容 {new_version} 不是纯数字 x.y.z（CI 会拦截），拒绝发版")
        info(f"版本号取自 VERSION: {new_version}")

    tag = f"win-v{new_version}"

    # tag 冲突检查（本地 + 远端）
    if git("rev-parse", "-q", "--verify", f"refs/tags/{tag}", capture=True, quiet=True).returncode == 0:
        die(f"本地已存在 tag {tag}；请换版本号或删除旧 tag")
    if git("ls-remote", "--exit-code", "--tags", "origin", f"refs/tags/{tag}", capture=True, quiet=True).returncode == 0:
        die(f"远端已存在 tag {tag}；请换版本号，或用 Actions 手动重跑覆盖")

    # ---------- 4. 同步 wails.json（本地构建一致性，CI 里也会 sed 一次） ----------
    wails = "cmd/desktop/wails.json"
    if os.path.isfile(wails):
        with open(wails, encoding="utf-8", newline="") as f:
            text = f.read()
        # 仅当 productVersion 不一致时才改写，保留原文件行尾（避免无意义的 CRLF/LF 变动）
        if f'"productVersion": "{new_version}"' not in text:
            text = re.sub(
                r'"productVersion": "[^"]*"',
                f'"productVersion": "{new_version}"',
                text,
            )
            with open(wails, "w", encoding="utf-8", newline="") as f:
                f.write(text)

    # ---------- 5. 提交版本变更 ----------
    git("add", "VERSION", check=True)
    if os.path.isfile(wails):
        git("add", wails, check=True)
    if git("diff", "--cached", "--quiet", quiet=True).returncode != 0:
        git("commit", "-m", f"chore: bump version to {new_version}", check=True)
        info(f"已提交版本号变更 -> {new_version}")

    # ---------- 6. 推送 + 打 tag ----------
    # 刷新 origin/main，让“待推送”列表准确；失败时不能继续发布。
    git("fetch", "origin", MAIN_BRANCH, quiet=True, check=True)

    info("待推送的提交:")
    git("log", "--oneline", f"origin/{MAIN_BRANCH}..HEAD")  # 失败仅显示提示，不阻断

    if not args.yes:
        try:
            ans = input(f"[release] 确认推送 {MAIN_BRANCH} 并打 tag {tag}？(y/N) ")
        except (EOFError, KeyboardInterrupt):
            die("已取消")
        if ans.strip().lower() not in ("y", "yes"):
            die("已取消")

    info(f"push {MAIN_BRANCH} ...")
    git("push", "origin", MAIN_BRANCH, check=True)

    info(f"打 tag {tag} 并推送 ...")
    git("tag", tag, check=True)
    git("push", "origin", tag, check=True)

    info("完成！已触发发版。查看: https://github.com/livvol/WeKnora-win/actions (Release Windows builds)")


if __name__ == "__main__":
    main()
