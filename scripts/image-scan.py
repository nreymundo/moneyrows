import datetime
import json
import os
import re
import sys


def approvals():
    today = datetime.datetime.now(datetime.timezone.utc).date()
    accepted = {}
    for entry in json.loads(os.getenv("TRIVY_EXCEPTIONS") or "[]"):
        if not re.fullmatch(r"https://github\.com/nreymundo/moneyrows/issues/\d+#issuecomment-\d+",
                            entry["approval"]) or not entry["justification"].strip():
            sys.exit("Missing owner approval or justification")
        if datetime.date.fromisoformat(entry["expires"]) > today:
            accepted[entry["id"], entry["package"], entry["installed"]] = entry
    return accepted


def evaluate(report):
    results = report["Results"]
    if (report["SchemaVersion"] != 2 or report["ArtifactType"] != "container_image"
            or not any(r["Type"] == "debian" for r in results)
            or not any(r["Type"] == "gobinary" and r["Target"] == "moneyrows" for r in results)):
        sys.exit("Invalid or incomplete Trivy image report")
    accepted = approvals()
    blocked = False
    for result in results:
        for finding in result.get("Vulnerabilities", []):
            key = finding["VulnerabilityID"], finding["PkgName"], finding["InstalledVersion"]
            fixed = finding.get("FixedVersion", "")
            severity = finding["Severity"]
            if severity not in ("UNKNOWN", "LOW", "MEDIUM", "HIGH", "CRITICAL") or not isinstance(fixed, str):
                sys.exit("Invalid Trivy severity or fix")
            status = "review"
            if fixed and severity in ("HIGH", "CRITICAL"):
                if key in accepted:
                    status = f"excepted until {accepted[key]['expires']} ({accepted[key]['approval']})"
                else:
                    status = "blocked"
                    blocked = True
            print(status, severity, *key, f"fix: {fixed or 'unavailable'}")
    return blocked


mode = sys.argv[1]
if mode not in ("release", "review"):
    sys.exit("Expected release or review")
sys.exit(int(evaluate(json.load(sys.stdin)) and mode == "release"))
