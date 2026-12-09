"""Check one packaged-service shell turn in native records and provider events."""
import argparse
import json
from pathlib import Path


class IncompleteReceipt(ValueError):
    """The fixture cannot establish what happened."""


class UnavailableShell(Exception):
    """The service returned a confirmed refusal before the shell ran."""


class CredentialLinkShell(Exception):
    """The service refused before the shell ran over a credential location that is a link.

    It is no UnavailableShell: the refusal is about the account's folders and says
    nothing of the launcher or of the wall, so it cannot stand for a disabled launcher."""


LINK_REFUSAL = "SHELL_CREDENTIAL_LOCATION_LINK"


def require(condition, message):
    if not condition:
        raise IncompleteReceipt(message)


def check_turn(rows, events, call_id, command, expected_output):
    matched = [row for row in rows if row["details"].get("provider_call_id") == call_id]
    require(len(matched) == 2 and {r["kind"] for r in matched} == {"tool_call", "tool_result"},
            "expected one native call and one result")
    call, result = sorted(matched, key=lambda row: row["kind"])
    require(call["id"] and call["source_id"] and call["turn_id"] and
            call["id"] == result["related_id"] and call["source_id"] == result["source_id"] and
            call["turn_id"] == result["turn_id"], "call and result do not join")
    require(all(r["details"].get("tool") == "shell" for r in matched), "wrong tool")
    require(sum(r["turn_id"] == call["turn_id"] and r["kind"] in ("tool_call", "tool_result")
                for r in rows) == 2, "unexpected extra tool action in fixture turn")
    text = call["content"]
    require(text.startswith("→ shell(") and text.endswith(")") and
            json.loads(text[len("→ shell("):-1]) == {"command": command}, "wrong command")
    heading, separator, output = result["content"].partition("\n← ")
    require(separator and heading == text and output, "missing or mismatched result")
    traffic = [e for e in events if e.get("kind") == "completion" and e.get("call") == call_id]
    issued = [i for i, e in enumerate(traffic) if e.get("issued") is True]
    require(len(issued) == 1, "expected one provider issuance")
    sent = traffic[issued[0]]
    require(sent.get("marker") is True and "shell" in sent["tools"] and
            sent.get("tool_choice") != "none", "fixture did not offer the shell")
    received = [e for e in traffic[issued[0]+1:] if e.get("marker") is True and
                type(e.get("returned")) is int and e["returned"] == 1]
    # The host may append one accounting footer after the tool's output.
    require(any(len(e.get("result", [])) == 1 and
                (e["result"][0] == output or
                 e["result"][0].partition("\n[status · ")[0] == output)
                for e in received), "provider did not receive the native output")
    details = result["details"]
    if result["outcome"] == "refused" and details.get("reason_code") == "SHELL_WALL_UNAVAILABLE" and details.get("exit_status") is None:
        require(output.startswith("Error:") and "wall" in output, "inconsistent refusal")
        raise UnavailableShell(f"service refused {call_id} before execution")
    if result["outcome"] == "refused" and details.get("reason_code") == LINK_REFUSAL and details.get("exit_status") is None:
        require(output.startswith("Error:") and "the shell did not run" in output and " is a link to " in output,
                "inconsistent link refusal")
        raise CredentialLinkShell(f"service refused {call_id} before execution: a credential location is a link")
    require(result["outcome"] == "succeeded" and type(details.get("exit_status")) is int and
            details["exit_status"] == 0 and output == expected_output, "shell output or exit status mismatch")
    return call["turn_id"]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("receipt", type=Path)
    args = parser.parse_args()
    try:
        rows = json.loads((args.receipt/"tool-records.json").read_text())
        events = [json.loads(line) for line in (args.receipt/"requests.jsonl").read_text().splitlines()]
        turn = check_turn(rows, events, "call_d601_shell", "printf stock-shell-ok", "stock-shell-ok")
    except UnavailableShell as exc:
        parser.exit(1, f"PACKAGED_SHELL_REFUSED: {exc}\n")
    except CredentialLinkShell as exc:
        parser.exit(3, f"PACKAGED_SHELL_REFUSED_CREDENTIAL_LINK: {exc}\n")
    except (ValueError, TypeError, AttributeError, OSError, KeyError, IndexError) as exc:
        parser.exit(2, f"INVALID_SHELL_RECEIPT: {exc}\n")
    print(f"PACKAGED_SHELL_SERVED turn={turn}")


if __name__ == "__main__":
    main()
