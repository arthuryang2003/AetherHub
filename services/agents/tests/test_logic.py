from pytest import mark, raises

from logic import CATALOG, generic_copy, github_path, metadata_draft, recommend


@mark.parametrize("value", [
    "http://github.com/org/repo", "https://github.com.evil.test/org/repo", "https://github.com@evil.test/org/repo",
    "https://user@github.com/org/repo", "https://github.com:443/org/repo", "https://github.com/org/repo/issues",
    "https://github.com/org/repo?x=y", "https://github.com/org/repo#x", "https://github.com/org/..",
    "https://github.com/org/%2e%2e", "https://github.com/org/.git", "https://api.github.com/org/repo",
    "https://github.com/org/repo\nhttps://example.com/x/y", "https://github.com/org/a\\b",
])
def test_rejects_noncanonical_inputs(value):
    with raises(ValueError):
        github_path(value)


def test_normalization_and_fork_source_deduplication():
    assert github_path(" HTTPS://GitHub.com/lipku/LiveTalking.git/ ") == "lipku/LiveTalking"
    report = metadata_draft({
        "private": False, "fork": True, "license": {"spdx_id": "MIT"}, "language": "Python",
        "html_url": "https://github.com/vendor/livetalking-plus",
        "source": {"html_url": "https://github.com/LIPKU/LiveTalking"},
    }, "vendor/livetalking-plus", ["https://github.com/lipku/livetalking.git"])
    assert report["status"] == "draft"
    assert report["duplicate"] and not report["allowed"]
    assert "apiVersion: aethermesh.io/v1" in report["agent_yaml"]
    assert "FROM scratch" in report["dockerfile"] and "python:3.12-slim" in report["dockerfile"]
    assert all(not line.startswith(("RUN ", "CMD ", "ADD ", "COPY ")) for line in report["dockerfile"].splitlines())


def test_permissive_licenses_and_unknown_findings():
    common = {"private": False, "html_url": "https://github.com/acme/bundle", "language": "Python"}
    assert metadata_draft({**common, "license": {"spdx_id": "Apache-2.0"}}, "acme/bundle", [])["allowed"]
    assert not metadata_draft({**common, "license": {"spdx_id": "AGPL-3.0-only"}}, "acme/bundle", [])["allowed"]
    assert not metadata_draft({**common, "license": {"spdx_id": "MIT"}, "archived": True}, "acme/bundle", [])["allowed"]
    report = metadata_draft({**common, "license": {"spdx_id": "MIT\nRUN echo x"}, "language": {"x": "y"}}, "acme/bundle", [])
    assert report["license"] == "UNKNOWN" and not report["allowed"]
    assert "RUN echo x" not in report["agent_yaml"]


def test_recommend_and_script_are_drafts_not_permissions():
    draft = recommend("我想用数字人卖货，商品：晨露咖啡。帮我自动扣费开播", list(CATALOG))
    assert draft["app_id"] == "digital-human"
    assert draft["prefill"]["product"] == "晨露咖啡"
    assert set(draft["prefill"]) == {"name", "product", "script"}
    assert "仍需在平台确认" in draft["reason"]
    copy = recommend("给晨露咖啡写文案，不直播", list(CATALOG))
    assert copy["app_id"] == "copywriter"
    assert copy["prefill"]["product"] == "晨露咖啡"
    assert generic_copy("晨露咖啡", "写一个标题").startswith("标题草稿")
