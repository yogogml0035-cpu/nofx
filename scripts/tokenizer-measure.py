#!/usr/bin/env python3
"""离线 tokenizer 内容计数（Item #31 / A7）。

用正式 tokenizer.json 对消息正文做内容计数，方法沿用调查：
每条消息单独 encode，``add_special_tokens=False``；不包含 provider message template、
网关缓存与账单 usage。计数用于与 ``kernel/testdata/tokenizer-measurements.json`` 的真实样本对照，
不作为硬预算上界（运行预算使用保守估算公式，见 store.EstimatePromptTokens）。

依赖：官方 ``tokenizers`` 包（DeepSeek 发布的 tokenizer.json）。
    python3 -m pip install tokenizers

用法：
    python3 scripts/tokenizer-measure.py \
        --tokenizer /path/to/deepseek_v4_tokenizer/tokenizer.json \
        --system system.txt --user user.txt [--response response.txt]

输出（stdout JSON）：system_content_tokens / user_content_tokens / total_content_tokens /
response_content_tokens。

若 tokenizer.json 的 SHA-256 与调查记录不一致，脚本会在 stderr 提示（不阻断）。
"""

import argparse
import hashlib
import json
import os
import re
import sys

EXPECTED_TOKENIZER_SHA256 = "89085f12ef79460ac5f66d1119325ddfc694b4ab209d80bbd81d35f081dc9614"

SAMPLE_RE = re.compile(r"^(decision-(\d+)-cycle-(\d+))\.user\.txt$")


def count_tokens(tokenizer_path: str, text_paths: list[str]) -> list[int]:
    try:
        from tokenizers import Tokenizer  # type: ignore
    except ImportError:
        print(
            "tokenizers is not installed; run: python3 -m pip install tokenizers",
            file=sys.stderr,
        )
        raise SystemExit(2)

    tokenizer = Tokenizer.from_file(tokenizer_path)
    counts = []
    for path in text_paths:
        with open(path, "r", encoding="utf-8") as handle:
            text = handle.read()
        encoding = tokenizer.encode(text, add_special_tokens=False)
        counts.append(len(encoding.ids))
    return counts


def main() -> int:
    parser = argparse.ArgumentParser(description="Offline content-token measurement")
    parser.add_argument("--tokenizer", required=True, help="path to tokenizer.json")
    parser.add_argument("--system", help="system prompt text file")
    parser.add_argument("--user", help="user prompt text file")
    parser.add_argument("--response", help="optional model response text file")
    parser.add_argument("--batch-dir", help="directory of rendered candidate prompts (candidate batch mode)")
    parser.add_argument("--out", help="write batch result JSON to this path")
    parser.add_argument("--candidate-sha", default="", help="candidate commit SHA recorded in the batch result")
    args = parser.parse_args()

    with open(args.tokenizer, "rb") as handle:
        digest = hashlib.sha256(handle.read()).hexdigest()
    if digest != EXPECTED_TOKENIZER_SHA256:
        print(
            f"warning: tokenizer sha256 {digest} differs from investigation record "
            f"{EXPECTED_TOKENIZER_SHA256}; counts may not be comparable",
            file=sys.stderr,
        )

    if args.batch_dir:
        result = measure_batch(args, digest)
        payload = json.dumps(result, ensure_ascii=False, indent=2)
        if args.out:
            with open(args.out, "w", encoding="utf-8") as handle:
                handle.write(payload + "\n")
        print(payload)
        return 0

    if not args.system or not args.user:
        parser.error("either --batch-dir or both --system and --user are required")

    paths = [args.system, args.user]
    if args.response:
        paths.append(args.response)
    counts = count_tokens(args.tokenizer, paths)

    result = {
        "tokenizer_sha256": digest,
        "add_special_tokens": False,
        "system_content_tokens": counts[0],
        "user_content_tokens": counts[1],
        "total_content_tokens": counts[0] + counts[1],
    }
    if args.response:
        result["response_content_tokens"] = counts[2]
    print(json.dumps(result, ensure_ascii=False, indent=2))
    return 0


def count_file(tokenizer, path: str) -> int:
    if not os.path.exists(path):
        return 0
    with open(path, "r", encoding="utf-8") as handle:
        text = handle.read()
    return len(tokenizer.encode(text, add_special_tokens=False).ids)


KLINE_RE = re.compile(r"^\d\d-\d\d \d\d:\d\d\s")
INDICATOR_RE = re.compile(r"^(EMA\d+|MACD|RSI\d+|BOLL [A-Za-z]+): (\[.*\])$")


def count_prompt_structure(path: str) -> tuple[int, int]:
    """统计新 user prompt 里的 K 线行与指标数组值数量（与调查 tokenizer_probe.py 同口径）。"""
    if not os.path.exists(path):
        return 0, 0
    with open(path, "r", encoding="utf-8") as handle:
        text = handle.read()
    kline_rows = 0
    indicator_values = 0
    for line in text.splitlines():
        if KLINE_RE.match(line):
            kline_rows += 1
            continue
        match = INDICATOR_RE.match(line)
        if match:
            try:
                indicator_values += len(json.loads(match.group(2)))
            except json.JSONDecodeError:
                continue
    return kline_rows, indicator_values


def measure_batch(args, digest: str) -> dict:
    try:
        from tokenizers import Tokenizer  # type: ignore
    except ImportError:
        print(
            "tokenizers is not installed; run: python3 -m pip install tokenizers",
            file=sys.stderr,
        )
        raise SystemExit(2)
    tokenizer = Tokenizer.from_file(args.tokenizer)

    results = []
    for name in sorted(os.listdir(args.batch_dir)):
        match = SAMPLE_RE.match(name)
        if not match:
            continue
        base, decision_id, cycle = match.group(1), int(match.group(2)), int(match.group(3))
        prefix = os.path.join(args.batch_dir, base)
        entry = {
            "decision_id": decision_id,
            "cycle_number": cycle,
            "old_system_content_tokens": count_file(tokenizer, prefix + ".stored-system.txt"),
            "old_user_content_tokens": count_file(tokenizer, prefix + ".stored-user.txt"),
            "new_system_content_tokens": count_file(tokenizer, prefix + ".system.txt"),
            "new_user_content_tokens": count_file(tokenizer, prefix + ".user.txt"),
        }
        entry["old_total_content_tokens"] = (
            entry["old_system_content_tokens"] + entry["old_user_content_tokens"]
        )
        entry["new_total_content_tokens"] = (
            entry["new_system_content_tokens"] + entry["new_user_content_tokens"]
        )
        entry["delta_total_content_tokens"] = (
            entry["new_total_content_tokens"] - entry["old_total_content_tokens"]
        )
        response_path = prefix + ".response.txt"
        if os.path.exists(response_path):
            entry["response_content_tokens"] = count_file(tokenizer, response_path)
        entry["empty_input"] = (
            entry["old_system_content_tokens"] == 0 and entry["old_user_content_tokens"] == 0
        )
        entry["kline_rows"], entry["indicator_values"] = count_prompt_structure(
            prefix + ".user.txt"
        )
        results.append(entry)

    valid = [r for r in results if not r["empty_input"]]
    empty = [r for r in results if r["empty_input"]]
    at_least = [r for r in results if r["decision_id"] in (97, 176, 321)]
    rows_ok = all(r["kline_rows"] == 2400 for r in valid) if valid else False
    indicators_ok = all(r["indicator_values"] == 6456 for r in valid) if valid else False
    return {
        "method": (
            "official DeepSeek V4 tokenizer.json content count per message, "
            "add_special_tokens=False; excludes provider message template, gateway cache and billing usage. "
            "Old prompts are the stored real requests; new prompts are rendered by the candidate code: "
            "system prompt rebuilt via kernel.BuildSystemPrompt from the frozen strategy config; user prompt "
            "keeps the real stored market data/history/candidate coins verbatim, replaces the Current Positions "
            "block with kernel.RenderPositionInfo using migrated DB fields, and inserts the candidate static "
            "Market Data Availability section. Empty record kept empty (no synthetic input)."
        ),
        "tokenizer_sha256": digest,
        "add_special_tokens": False,
        "valid_input_count": len(valid),
        "empty_input_count": len(empty),
        "sample_count": len(results),
        "wire_max_tokens": 32000,
        "capability_source": "official_deepseek_models_api",
        "context_window": 1048576,
        "provider_max_output_tokens": 393216,
        "model": "deepseek-v4.1-flash",
        "kline_rows": 2400,
        "indicator_values": 6456,
        "all_valid_have_2400_kline_rows": rows_ok,
        "all_valid_have_6456_indicator_values": indicators_ok,
        "candidate_sha": args.candidate_sha,
        "results": results,
        "at_least_97_176_321": at_least,
    }


if __name__ == "__main__":
    raise SystemExit(main())