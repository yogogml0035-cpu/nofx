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
import sys

EXPECTED_TOKENIZER_SHA256 = "89085f12ef79460ac5f66d1119325ddfc694b4ab209d80bbd81d35f081dc9614"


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
    parser.add_argument("--system", required=True, help="system prompt text file")
    parser.add_argument("--user", required=True, help="user prompt text file")
    parser.add_argument("--response", help="optional model response text file")
    args = parser.parse_args()

    with open(args.tokenizer, "rb") as handle:
        digest = hashlib.sha256(handle.read()).hexdigest()
    if digest != EXPECTED_TOKENIZER_SHA256:
        print(
            f"warning: tokenizer sha256 {digest} differs from investigation record "
            f"{EXPECTED_TOKENIZER_SHA256}; counts may not be comparable",
            file=sys.stderr,
        )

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


if __name__ == "__main__":
    raise SystemExit(main())