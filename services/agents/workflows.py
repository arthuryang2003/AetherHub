"""Bounded local workflows. No network, shell, filesystem or model access."""
from __future__ import annotations

import csv
import io
import re
import unicodedata
from decimal import Decimal, localcontext

MAX_ROWS = 500
MAX_COLUMNS = 24
NUMBER = re.compile(r"[+-]?[0-9]{1,15}(?:\.[0-9]{1,6})?")
HAN = re.compile(r"[\u3400-\u9fff]+")
WORDS = re.compile(r"[a-z0-9][a-z0-9_-]*", re.ASCII)


def _num(value: Decimal) -> str:
    whole = format(value, "f")
    return (whole.rstrip("0").rstrip(".") if "." in whole else whole) if value else "0"


def csv_insights(title: str, source: str) -> str:
    reader = csv.reader(io.StringIO(source.lstrip("\ufeff"), newline=""), strict=True)
    try:
        raw_header = next(reader, [])
        columns = [column.strip() for column in raw_header]
        if not (1 <= len(columns) <= MAX_COLUMNS and len(set(columns)) == len(columns)) or any(
            not column or len(column) > 48 or not column.isprintable() for column in columns
        ):
            raise ValueError("CSV 需包含 1–24 个非空、不重复的列名；列名限 48 字。")
        rows = []
        for row in reader:
            if not row:
                continue
            if len(row) != len(columns) or len(rows) >= MAX_ROWS:
                raise ValueError("CSV 每行列数须一致，最多 500 行数据。")
            rows.append([cell.strip() for cell in row])
    except csv.Error:
        raise ValueError("CSV 格式错误，请检查引号和逗号。") from None
    if not rows:
        raise ValueError("CSV 至少需要一行数据。")
    lines = [f"{title}｜CSV 检查报告", f"数据行：{len(rows)}；列数：{len(columns)}；完全重复行：{len(rows) - len({tuple(r) for r in rows})}。", ""]
    numeric_indices: list[int] = []
    group_index = None
    for index, (header, cells) in enumerate(zip(columns, zip(*rows))):
        nonblank = [cell for cell in cells if cell]
        stats = f"- {header}：空白 {len(cells) - len(nonblank)}；不同非空值 {len(set(nonblank))}"
        if nonblank and all(NUMBER.fullmatch(cell) for cell in nonblank) and not any(re.match(r"[+-]?0[0-9]", cell) for cell in nonblank):
            numeric_indices.append(index)
            with localcontext() as context:
                context.prec = 40
                values = list(map(Decimal, nonblank))
                total = sum(values, Decimal(0))
                mean = (total / len(values)).quantize(Decimal("0.0001"))
                stats += f"；合计 {_num(total)}；均值 {_num(mean)}（最多 4 位小数）；最小 {_num(min(values))}；最大 {_num(max(values))}"
        elif group_index is None and (2 <= len(set(nonblank)) <= 12) and all(cell.isprintable() and len(cell) <= 48 for cell in nonblank):
            group_index = index
        lines.append(stats)
    if group_index is not None and numeric_indices:
        groups: dict[str, list[list[str]]] = {}
        for row in rows:
            if row[group_index]:
                groups.setdefault(row[group_index], []).append(row)
        lines.append(f"\n按 {columns[group_index]} 分组（排除空白组，最多显示前 8 组、3 个数值列）：")
        ordered = sorted(groups.items(), key=lambda entry: (-len(entry[1]), entry[0]))
        with localcontext() as context:
            context.prec = 40
            for group, members in ordered[:8]:
                sums = []
                for index in numeric_indices[:3]:
                    available = [Decimal(row[index]) for row in members if row[index]]
                    sums.append(f"{columns[index]}合计：{_num(sum(available, Decimal(0))) if available else '无数值'}")
                lines.append(f"- {group}：{len(members)} 行；" + "；".join(sums))
        if len(groups) > 8:
            lines.append(f"… 其余 {len(groups) - 8} 组未展示。")
    lines.append("\n仅对所有非空值都为普通数字的列计算统计；不识别货币或百分号，不更改原表。")
    return "\n".join(lines)


def _terms(text: str) -> set[str]:
    text = unicodedata.normalize("NFKC", text).casefold()
    tokens = set(WORDS.findall(text))
    for span in HAN.findall(text):
        if len(span) == 1:
            tokens.add(span)
        else:
            tokens.update(span[i:i+2] for i in range(len(span) - 1))
    return tokens


def knowledge_digest(query: str, source: str) -> str:
    terms = _terms(query)
    if not terms:
        raise ValueError("请输入包含中文词或英数关键词的问题。")
    if not source.strip():
        raise ValueError("请粘贴包含原文的纯文本。")
    matches = []
    for number, line in enumerate(source.splitlines(), start=1):
        line = line.strip()
        if not line:
            continue
        matched = terms & _terms(line)
        if matched:
            matches.append((-len(matched), number, line))
    intro = f"检索问题：{query}\n范围：仅检索本次粘贴的原文；以下为摘录，不是推断答案。"
    if not matches:
        return f"{intro}\n\n没有找到包含查询关键词的原文行。可尝试更短的关键词或补充资料。"
    excerpts = []
    for _, number, line in sorted(matches)[:6]:
        if len(line) > 440:
            # Preserve context around a matching literal rather than silently showing only the beginning.
            normalized = unicodedata.normalize("NFKC", line).casefold()
            positions = [normalized.find(term) for term in sorted(terms) if term in _terms(line)]
            first = min((pos for pos in positions if pos >= 0), default=0) if len(normalized) == len(line) else 0
            start = max(0, first - 140)
            line = ("…" if start else "") + line[start:start+440] + ("…" if len(line) > start+440 else "")
        excerpts.append(f"[原文第 {number} 行] {line}")
    return f"{intro}\n\n" + "\n".join(excerpts)


WORKFLOWS = {"csv-insights": csv_insights, "knowledge-digest": knowledge_digest}
