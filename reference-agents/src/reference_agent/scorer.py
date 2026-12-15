"""Deterministic scorer: normalized exact match, no model judgment."""

from __future__ import annotations

import re
import unicodedata

# LF and CRLF line endings are accepted; the carriage return is not part of the
# capture. Only horizontal whitespace is allowed around the marker and colon so
# an empty marker cannot swallow a following line.
_ANSWER_LINE = re.compile(r"(?im)^[ \t]*answer[ \t]*:[ \t]*(?P<value>[^\r\n]+)\r?$")


def normalize(text: str) -> str:
    """Normalize a candidate answer for comparison.

    NFKC, caseless compare, all whitespace collapsed to single spaces, and
    trailing/leading punctuation stripped from the whole string. The
    normalization is total and deterministic: the same input always yields the
    same output on any platform.
    """
    if not isinstance(text, str):
        return ""
    normalized = unicodedata.normalize("NFKC", text).casefold()
    normalized = " ".join(normalized.split())
    return normalized.strip().strip(".,;:!?¡¿\"'`")


def extract_answer(content: str) -> str | None:
    """Extract the final answer from model output.

    The agent is instructed to finish with a single ``Answer: <value>`` line.
    When several such lines exist the last one wins. Returns ``None`` when no
    such line is present; callers treat that as an unparseable answer.
    """
    if not isinstance(content, str):
        return None
    matches = _ANSWER_LINE.findall(content)
    if not matches:
        return None
    value = matches[-1].strip()
    return value or None


def answers_match(expected: str, actual: str | None) -> bool:
    """Return True when ``actual`` matches ``expected`` after normalization."""
    if actual is None:
        return False
    return normalize(expected) == normalize(actual)


def score_answers(expected: list[str], actual: list[str | None]) -> tuple[int, float]:
    """Score parallel lists of expected and actual answers.

    Returns ``(correct, accuracy)`` where accuracy is ``correct / len(expected)``
    and 0.0 for an empty task set. Length mismatch raises ValueError: scoring a
    partial run would silently inflate or deflate the metric.
    """
    if len(expected) != len(actual):
        raise ValueError(f"expected {len(expected)} answers, got {len(actual)}")
    if not expected:
        return 0, 0.0
    correct = sum(1 for exp, act in zip(expected, actual) if answers_match(exp, act))
    return correct, correct / len(expected)
