from reference_agent import scorer


def test_normalize_casefolds_and_collapses_whitespace():
    assert scorer.normalize("  HN-7QU2-1143  ") == "hn-7qu2-1143"
    assert scorer.normalize("HN-7QU2 \n\t 1143") == "hn-7qu2 1143"


def test_normalize_strips_trailing_punctuation():
    assert scorer.normalize("HN-7QU2-1143.") == "hn-7qu2-1143"
    assert scorer.normalize("HN-7QU2-1143?") == "hn-7qu2-1143"


def test_normalize_nfkc_fullwidth():
    # full-width ASCII folds to ASCII under NFKC
    assert scorer.normalize("ＨＮ-7QU2-1143") == "hn-7qu2-1143"


def test_normalize_non_string():
    assert scorer.normalize(None) == ""
    assert scorer.normalize(123) == ""


def test_extract_answer_last_line_wins():
    content = "thinking\nAnswer: A-1\nmore\nAnswer: B-2\n"
    assert scorer.extract_answer(content) == "B-2"


def test_extract_answer_case_and_spacing_insensitive():
    assert scorer.extract_answer("answer:   value-x") == "value-x"
    assert scorer.extract_answer("ANSWER:value-x") == "value-x"


def test_extract_answer_missing_or_empty():
    assert scorer.extract_answer("no marker here") is None
    assert scorer.extract_answer("Answer:   \n") is None


def test_answers_match():
    assert scorer.answers_match("HN-7QU2-1143", "hn-7qu2-1143")
    assert not scorer.answers_match("HN-7QU2-1143", "HN-7QU2-1144")
    assert not scorer.answers_match("HN-7QU2-1143", None)


def test_score_answers():
    correct, accuracy = scorer.score_answers(["a", "b", "c"], ["a", None, "C "])
    assert correct == 2
    assert accuracy == 2 / 3


def test_score_answers_empty():
    assert scorer.score_answers([], []) == (0, 0.0)


def test_score_answers_length_mismatch():
    import pytest

    with pytest.raises(ValueError):
        scorer.score_answers(["a"], [])


def test_extract_answer_crlf_line_endings():
    assert scorer.extract_answer("thinking\r\nAnswer: CRLF-1\r\n") == "CRLF-1"
    assert scorer.extract_answer("Answer: CR-2\r") == "CR-2"
    # the carriage return is not part of the capture
    assert scorer.answers_match("CRLF-1", scorer.extract_answer("Answer: CRLF-1\r\n"))


def test_extract_answer_empty_marker_does_not_consume_next_line():
    # an answer marker with no value on its line must not capture a following line
    assert scorer.extract_answer("Answer:\n\nNext line") is None
    # horizontal whitespace around the marker is still accepted
    assert scorer.extract_answer("  Answer  :  padded-line-ok  ") == "padded-line-ok"
    # vertical whitespace may not separate the marker from the colon
    assert scorer.extract_answer("Answer\n: detached-colon") is None
