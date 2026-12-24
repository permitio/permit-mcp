"""Tests for format_audit.py, the dependency audit's summary, annotations, JSON report and gate.

Run with:
uv run --only-dev pytest -c .github/scripts/pytest.ini .github/scripts/test_format_audit.py
"""

from __future__ import annotations

import json
import subprocess
import sys
from pathlib import Path
from typing import Any

import pytest

SCRIPT = Path(__file__).parent / "format_audit.py"

sys.path.insert(0, str(Path(__file__).parent))

from format_audit import (  # noqa: E402 - importable once sys.path has its directory
    NO_FIX,
    Finding,
    merge,
    parse_trivy,
    render,
    render_annotations,
    render_check_report,
    trivy_scanned_nothing,
)


def run(*args: str) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        [sys.executable, str(SCRIPT), *args], capture_output=True, text=True, check=False
    )


def finding(severity: str = "HIGH", fixed: str = "2.0", **kwargs: str) -> Finding:
    fields = {
        "vuln_id": "CVE-1",
        "package": "pkg",
        "installed": "1.0",
        "title": "t",
        "url": "",
        **kwargs,
    }
    return Finding(severity=severity, fixed=fixed, sources={"trivy"}, **fields)


def vuln(**overrides: str) -> dict[str, str]:
    return {
        "VulnerabilityID": "CVE-2026-0001",
        "PkgName": "aiohttp",
        "InstalledVersion": "3.14.3",
        "FixedVersion": "3.14.4",
        "Severity": "HIGH",
        "Title": "Request smuggling in the HTTP parser",
        "PrimaryURL": "https://avd.aquasec.com/nvd/cve-2026-0001",
        **overrides,
    }


def trivy_report(*vulns: dict[str, str]) -> dict[str, Any]:
    report = clean_report()
    report["Results"][0]["Vulnerabilities"] = list(vulns)
    return report


def clean_report() -> dict[str, Any]:
    """What Trivy writes for a scanned file with no advisories: a Target, and packages."""
    return {
        "SchemaVersion": 2,
        "Results": [
            {
                "Target": "requirements.txt",
                "Class": "lang-pkgs",
                "Type": "pip",
                "Packages": [{"Name": "aiohttp", "Version": "3.14.3"}],
            }
        ],
    }


def write(
    tmp_path: Path, tree: str, content: object, pins: tuple[str, ...] = ("aiohttp==3.14.3",)
) -> str:
    """Plant compiled requirements and their Trivy report independently."""
    report = tmp_path / f"trivy-{tree}.json"
    report.write_text(content if isinstance(content, str) else json.dumps(content))
    (tmp_path / tree).mkdir(exist_ok=True)
    lines = "".join(f"{pin}\n    # via permit-mcp\n" for pin in pins)
    (tmp_path / tree / "requirements.txt").write_text(f"# compiled\n{lines}")
    return tree


def audit(tmp_path: Path, *args: str) -> subprocess.CompletedProcess[str]:
    return run("--dir", str(tmp_path), *args)


# --- the gate ----------------------------------------------------------------


def test_gate_passes_a_clean_tree(tmp_path: Path) -> None:
    result = audit(tmp_path, write(tmp_path, "floor", clean_report()), "--gate")
    assert result.returncode == 0
    assert result.stdout == ""


def test_gate_blocks_a_fixable_high_finding(tmp_path: Path) -> None:
    result = audit(tmp_path, write(tmp_path, "floor", trivy_report(vuln())), "--gate")
    assert result.returncode == 1
    assert result.stdout == "", "--gate prints to stderr only"
    assert "HIGH CVE-2026-0001 aiohttp 3.14.3 -> 3.14.4" in result.stderr


def test_gate_blocks_a_fixable_critical_finding_in_any_tree(tmp_path: Path) -> None:
    clean = write(tmp_path, "ceiling", clean_report())
    vulnerable = write(tmp_path, "dev", trivy_report(vuln(Severity="CRITICAL")))
    assert audit(tmp_path, clean, vulnerable, "--gate").returncode == 1


@pytest.mark.parametrize("severity", ["MEDIUM", "LOW", "UNKNOWN"])
def test_gate_passes_findings_below_high(tmp_path: Path, severity: str) -> None:
    result = audit(
        tmp_path, write(tmp_path, "floor", trivy_report(vuln(Severity=severity))), "--gate"
    )
    assert result.returncode == 0


def test_gate_passes_a_high_finding_with_no_fix(tmp_path: Path) -> None:
    result = audit(
        tmp_path, write(tmp_path, "floor", trivy_report(vuln(FixedVersion=""))), "--gate"
    )
    assert result.returncode == 0


@pytest.mark.parametrize(
    "content",
    ["", "{{{ truncated", {"SchemaVersion": 2, "Results": None}, {"Results": []}, {"Results": 1}],
    ids=["empty file", "not json", "results null", "no results", "malformed results"],
)
def test_gate_exits_2_when_a_scan_did_not_complete(tmp_path: Path, content: object) -> None:
    clean = write(tmp_path, "ceiling", clean_report())
    result = audit(tmp_path, clean, write(tmp_path, "floor", content), "--gate")
    assert result.returncode == 2, "a scan that did not complete must never pass"
    assert "trivy:floor" in result.stderr


def test_gate_exits_2_on_an_empty_tree(tmp_path: Path) -> None:
    # What Trivy writes, exiting 0, for a tree whose requirements.txt is empty.
    empty_tree = {"SchemaVersion": 2, "ArtifactName": "runtime-floor", "Results": None}
    result = audit(tmp_path, write(tmp_path, "floor", empty_tree), "--gate")
    assert result.returncode == 2
    assert "empty scan, not a clean one" in result.stderr


def test_gate_exits_2_on_a_missing_report(tmp_path: Path) -> None:
    result = audit(tmp_path, "absent", "--gate")
    assert result.returncode == 2
    assert "could not read" in result.stderr


def test_gate_exits_2_rather_than_1_when_a_tree_is_missing_beside_a_finding(
    tmp_path: Path,
) -> None:
    vulnerable = write(tmp_path, "ceiling", trivy_report(vuln()))
    result = audit(tmp_path, vulnerable, "absent", "--gate")
    assert result.returncode == 2


@pytest.mark.parametrize("pinned", [0, 2, 35])
def test_gate_exits_2_when_trivy_listed_other_than_the_tree(tmp_path: Path, pinned: int) -> None:
    # A scan without --list-all-pkgs lists no package, and a scan of the wrong
    # file lists other packages: neither covered the tree.
    pins = tuple(f"pkg{index}==1.0" for index in range(pinned))
    result = audit(tmp_path, write(tmp_path, "floor", clean_report(), pins), "--gate")
    assert result.returncode == 2
    assert "Trivy lists 1 packages but" in result.stderr
    assert f"pins {pinned}" in result.stderr


@pytest.mark.parametrize("pin", ["other==3.14.3", "aiohttp==3.14.4"])
def test_gate_rejects_the_right_count_of_wrong_packages(tmp_path: Path, pin: str) -> None:
    result = audit(tmp_path, write(tmp_path, "floor", clean_report(), (pin,)), "--gate")
    assert result.returncode == 2
    assert pin in result.stderr
    assert "aiohttp==3.14.3" in result.stderr


def test_gate_rejects_a_duplicate_in_place_of_a_missing_pin(tmp_path: Path) -> None:
    report = clean_report()
    report["Results"][0]["Packages"] *= 2
    pins = ("aiohttp==3.14.3", "other==1.0")
    result = audit(tmp_path, write(tmp_path, "floor", report, pins), "--gate")
    assert result.returncode == 2
    assert "other==1.0" in result.stderr


def test_gate_compares_normalized_names_in_any_order(tmp_path: Path) -> None:
    report = clean_report()
    report["Results"][0]["Packages"].append({"Name": "my_Pkg", "Version": "1.0"})
    pins = ("-e file:///local/project", "My.-Pkg==1.0", "AIOHTTP==3.14.3")
    result = audit(tmp_path, write(tmp_path, "floor", report, pins), "--gate")
    assert result.returncode == 0, result.stderr


@pytest.mark.parametrize("packages", [[None], [{"Name": "aiohttp"}], [{"Version": "1"}], 1])
def test_gate_rejects_malformed_packages(tmp_path: Path, packages: object) -> None:
    report = clean_report()
    report["Results"][0]["Packages"] = packages
    result = audit(tmp_path, write(tmp_path, "floor", report), "--gate")
    assert result.returncode == 2
    assert "trivy:floor" in result.stderr


@pytest.mark.parametrize(
    "vulnerabilities",
    [
        vuln(),
        None,
        "unexpected",
        1,
        [None],
        [{}],
        [vuln(), "unexpected"],
        [vuln(VulnerabilityID="")],
        [vuln(PkgName=" ")],
        [vuln(Severity="")],
        [{**vuln(), "Severity": ["HIGH"]}],
        [{**vuln(), "InstalledVersion": []}],
        [{**vuln(), "FixedVersion": False}],
        [vuln(FixedVersion=" ")],
    ],
)
def test_gate_rejects_malformed_vulnerabilities(tmp_path: Path, vulnerabilities: object) -> None:
    report = clean_report()
    report["Results"][0]["Vulnerabilities"] = vulnerabilities
    result = audit(tmp_path, write(tmp_path, "floor", report), "--gate")
    assert result.returncode == 2
    assert "trivy:floor" in result.stderr
    assert "Vulnerabilities" in result.stderr


@pytest.mark.parametrize("malformed", [None, {}, {"Target": " "}])
def test_a_malformed_result_alongside_a_clean_one_is_incomplete(
    tmp_path: Path, malformed: object
) -> None:
    report = clean_report()
    report["Results"].append(malformed)
    tree = write(tmp_path, "floor", report)
    assert audit(tmp_path, tree, "--gate").returncode == 2
    assert "The audit did not complete" in audit(tmp_path, tree).stdout
    assert json.loads(audit(tmp_path, tree, "--check-report").stdout)["result"] == "error"


def test_gate_passes_an_empty_vulnerability_list(tmp_path: Path) -> None:
    assert audit(tmp_path, write(tmp_path, "floor", trivy_report()), "--gate").returncode == 0


@pytest.mark.parametrize("pins", [(), ("aiohttp==3.14.3",)])
def test_gate_exits_2_when_a_report_lists_no_packages(
    tmp_path: Path, pins: tuple[str, ...]
) -> None:
    report = clean_report()
    del report["Results"][0]["Packages"]
    result = audit(tmp_path, write(tmp_path, "floor", report, pins), "--gate")
    assert result.returncode == 2
    assert "without --list-all-pkgs" in result.stderr


def test_gate_rejects_a_tree_with_an_unpinned_dependency(tmp_path: Path) -> None:
    pins = ("aiohttp==3.14.3", "other>=1.0")
    result = audit(tmp_path, write(tmp_path, "floor", clean_report(), pins), "--gate")
    assert result.returncode == 2
    assert "expected a name==version pin" in result.stderr


def test_gate_exits_2_when_the_tree_is_missing(tmp_path: Path) -> None:
    write(tmp_path, "floor", clean_report())
    (tmp_path / "floor" / "requirements.txt").unlink()
    result = audit(tmp_path, "floor", "--gate")
    assert result.returncode == 2
    assert "could not read" in result.stderr


def test_no_tree_argument_exits_2(tmp_path: Path) -> None:
    assert audit(tmp_path, "--gate").returncode == 2


def test_no_dir_argument_exits_2() -> None:
    assert run("runtime-floor", "--gate").returncode == 2


# --- the summary -------------------------------------------------------------


def test_summary_of_a_clean_tree_says_clean(tmp_path: Path) -> None:
    result = audit(tmp_path, write(tmp_path, "floor", clean_report()), "--context", "the trees")
    assert result.returncode == 0
    assert "No known vulnerabilities" in result.stdout
    assert "_Scanned: the trees_" in result.stdout


@pytest.mark.parametrize("content", ["", "{{{", {"Results": None}])
def test_summary_of_a_broken_report_exits_0_and_does_not_say_clean(
    tmp_path: Path, content: object
) -> None:
    result = audit(tmp_path, write(tmp_path, "floor", content))
    assert result.returncode == 0, "the summary is still written; the gate fails the job"
    assert "The audit did not complete" in result.stdout
    assert "No known vulnerabilities" not in result.stdout


def test_one_broken_tree_does_not_hide_another_trees_findings(tmp_path: Path) -> None:
    vulnerable = write(tmp_path, "ceiling", trivy_report(vuln()))
    result = audit(tmp_path, vulnerable, write(tmp_path, "floor", "{{{"))
    assert "CVE-2026-0001" in result.stdout
    assert "The audit did not complete" in result.stdout


def test_summary_names_the_trees_a_finding_is_in(tmp_path: Path) -> None:
    ceiling = write(tmp_path, "runtime-ceiling", trivy_report(vuln()))
    floor = write(tmp_path, "runtime-floor", trivy_report(vuln()))
    result = audit(tmp_path, ceiling, floor)
    assert result.stdout.count("CVE-2026-0001") >= 1
    assert "| runtime-ceiling, runtime-floor |" in result.stdout


def test_summary_says_how_to_fix_a_blocking_finding() -> None:
    out = render([finding()], [], "")
    assert "1 fixable HIGH/CRITICAL advisory** block this change" in out
    assert "exclude-newer-package = { <package> = false }" in out


def test_an_unfixable_critical_is_not_described_as_none() -> None:
    out = render([finding("CRITICAL", NO_FIX)], [], "")
    assert "none HIGH or CRITICAL" not in out
    assert "1 HIGH/CRITICAL** with no fix yet" in out


def test_mixed_fixable_and_unfixable_counts_both() -> None:
    out = render([finding(), finding("CRITICAL", NO_FIX, vuln_id="CVE-2")], [], "")
    assert "1 fixable HIGH/CRITICAL advisory" in out
    assert "A further 1 HIGH/CRITICAL have no fix yet" in out


def test_findings_below_high_do_not_claim_to_block() -> None:
    assert "They do not block" in render([finding("MEDIUM")], [], "")


# --- untrusted advisory text -------------------------------------------------


def test_a_pipe_in_a_package_name_cannot_break_the_table() -> None:
    assert "evil\\|pkg" in render([finding(package="evil|pkg")], [], "")


def test_backticks_in_advisory_text_cannot_close_the_fence() -> None:
    out = render([finding(title="benign ``` <script>alert(1)</script>")], [], "")
    body = out.split("~~~~~~")[1]
    assert "```" in body


def test_a_non_https_url_is_not_a_link() -> None:
    out = render([finding(url="javascript:alert(1)")], [], "")
    assert "javascript:" not in out


def test_annotations_cannot_forge_a_workflow_command() -> None:
    out = render_annotations([finding("CRITICAL", title="one\n::error::forged\rmore")])
    assert "\n" not in out
    assert "\r" not in out
    assert out.startswith("::error title=CRITICAL: CVE-1 in pkg::")
    assert "%0A::error::forged%0Dmore" in out


def test_annotations_escape_percent_before_newlines() -> None:
    assert "100%25%0Anext" in render_annotations([finding(title="100%\nnext")])


def test_annotations_cover_blocking_findings_only() -> None:
    out = render_annotations(
        [
            finding("HIGH", vuln_id="CVE-HIGH"),
            finding("MEDIUM", vuln_id="CVE-MED"),
            finding("CRITICAL", NO_FIX, vuln_id="CVE-NOFIX"),
        ]
    )
    assert "CVE-HIGH" in out
    assert "CVE-MED" not in out
    assert "CVE-NOFIX" not in out


# --- the JSON report -----------------------------------------------------------


def check_report(findings: list[Finding], errors: list[str] | None = None) -> dict[str, Any]:
    report: dict[str, Any] = json.loads(render_check_report(findings, errors or []))
    return report


@pytest.mark.parametrize(
    ("findings", "result", "counts"),
    [
        ([], "passed", (0, 0, 0)),
        ([finding("HIGH"), finding("CRITICAL")], "found", (2, 0, 0)),
        ([finding("HIGH", NO_FIX)], "found", (0, 1, 0)),
        ([finding("MEDIUM"), finding("LOW", NO_FIX), finding("UNKNOWN")], "found", (0, 0, 3)),
        ([finding("HIGH"), finding("HIGH", NO_FIX), finding("LOW")], "found", (1, 1, 1)),
    ],
    ids=["none", "fixable", "no fix", "lower", "one of each"],
)
def test_the_report_counts_each_kind_of_advisory(
    findings: list[Finding], result: str, counts: tuple[int, int, int]
) -> None:
    report = check_report(findings)
    assert report["result"] == result
    assert (report["fixable"], report["unfixed"], report["lower"]) == counts


def test_the_report_lists_the_worst_kind_of_advisory_only() -> None:
    fixable = finding("HIGH", package="fixable")
    unfixed = finding("CRITICAL", NO_FIX, package="unfixed")
    lower = finding("LOW", package="lower")
    assert check_report([unfixed, fixable, lower])["lines"] == [
        "`fixable` 1.0: 1 advisory (HIGH worst), CVE-1 fixed in `2.0`"
    ]
    assert check_report([unfixed, lower])["lines"] == [
        "`unfixed` 1.0: 1 advisory (CRITICAL worst), no fix available"
    ]
    assert check_report([lower])["lines"] == [
        "`lower` 1.0: 1 advisory (LOW worst), CVE-1 fixed in `2.0`"
    ]


def test_the_report_lists_each_package_once_with_the_fix_for_each_advisory(
    tmp_path: Path,
) -> None:
    trivy = trivy_report(
        vuln(FixedVersion="3.14.10"),
        vuln(VulnerabilityID="CVE-2026-0002", FixedVersion="3.14.9", Severity="CRITICAL"),
    )
    result = audit(tmp_path, write(tmp_path, "floor", trivy), "--check-report")
    assert result.returncode == 0
    assert json.loads(result.stdout) == {
        "result": "found",
        "fixable": 2,
        "unfixed": 0,
        "lower": 0,
        "lines": [
            (
                "`aiohttp` 3.14.3: 2 advisories (CRITICAL worst), CVE-2026-0002 fixed in "
                "`3.14.9`, CVE-2026-0001 fixed in `3.14.10`"
            )
        ],
    }


def test_the_report_lists_every_package_by_name() -> None:
    names = [f"pkg{index:02}" for index in range(12)]
    lines = check_report([finding(package=name) for name in reversed(names)])["lines"]
    assert [line.split("`")[1] for line in lines] == names


def test_the_report_of_an_incomplete_audit_is_an_error_without_findings(tmp_path: Path) -> None:
    vulnerable = write(tmp_path, "ceiling", trivy_report(vuln()))
    result = audit(tmp_path, vulnerable, "absent", "--check-report")
    assert result.returncode == 0
    assert json.loads(result.stdout) == {
        "result": "error",
        "reason": "A scan report is missing or unreadable.",
    }


# --- parsing and merging -------------------------------------------------------


def test_parse_trivy_handles_missing_results() -> None:
    assert parse_trivy(None) == []
    assert parse_trivy({"Results": None}) == []


def test_a_missing_fixed_version_reads_as_no_fix() -> None:
    advisory = vuln()
    del advisory["FixedVersion"]
    assert parse_trivy(trivy_report(advisory))[0].fixed == NO_FIX


def test_an_unknown_severity_is_kept_as_unknown() -> None:
    assert parse_trivy(trivy_report(vuln(Severity="SEVERE")))[0].severity == "UNKNOWN"


def test_merge_keeps_the_worst_severity_and_a_known_fix() -> None:
    low = finding("LOW", NO_FIX)
    low.sources = {"trivy:a"}
    high = finding("HIGH", "2")
    high.sources = {"trivy:b"}
    merged = merge([[low], [high]])
    assert len(merged) == 1
    assert (merged[0].severity, merged[0].fixed) == ("HIGH", "2")
    assert merged[0].sources == {"trivy:a", "trivy:b"}


def test_merge_sorts_critical_first() -> None:
    merged = merge([[finding("LOW", vuln_id="A"), finding("CRITICAL", vuln_id="B")]])
    assert [f.severity for f in merged] == ["CRITICAL", "LOW"]


@pytest.mark.parametrize(
    "doc", [None, {}, [], {"Results": None}, {"Results": []}, {"Results": [{"Class": "x"}]}]
)
def test_reports_with_no_scanned_target_are_detected(doc: object) -> None:
    assert trivy_scanned_nothing(doc) is True


def test_a_real_report_is_not_empty() -> None:
    assert trivy_scanned_nothing(clean_report()) is False
    assert trivy_scanned_nothing(trivy_report(vuln())) is False
