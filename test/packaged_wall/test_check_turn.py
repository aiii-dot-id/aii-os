import unittest

from check_turn import check_turn, IncompleteReceipt, UnavailableShell


class PackagedShellTurnTest(unittest.TestCase):
    def setUp(self):
        self.cid = "fixture-shell"
        self.command = "printf stock-shell-ok"
        self.output = "stock-shell-ok"
        call = dict(kind="tool_call", id="c", source_id="s", turn_id="t",
                    content='→ shell({"command":"printf stock-shell-ok"})',
                    details=dict(tool="shell", provider_call_id=self.cid))
        result = dict(kind="tool_result", id="r", related_id="c", turn_id="t", source_id="s",
                      content=call["content"]+"\n← "+self.output, outcome="succeeded",
                      details=dict(tool="shell", provider_call_id=self.cid,exit_status=0))
        self.rows = [call, result]
        self.events = [dict(kind="completion",call=self.cid,marker=True,issued=True,tools=["shell"],tool_choice=None),
                       dict(kind="completion",call=self.cid,marker=True,issued=False,returned=1,result=[self.output])]

    def read(self):
        return check_turn(self.rows,self.events,self.cid,self.command,self.output)

    def test_joined_turn(self):
        self.assertEqual(self.read(), "t")

    def test_provider_accounting_footer(self):
        self.events[1]["result"] = [self.output+"\n[status · calls 1: 1 ok]"]
        self.assertEqual(self.read(), "t")

    def test_missing_or_wrong_result(self):
        for value in ([],["old "+self.output],["other"],[self.output,"second"]):
            with self.subTest(value=value):
                self.events[1]["result"] = value
                with self.assertRaises(IncompleteReceipt): self.read()

    def test_wrong_turn_or_parent(self):
        for key in ("related_id","turn_id","source_id"):
            with self.subTest(key=key):
                before=self.rows[1][key]
                self.rows[1][key] = "different"
                with self.assertRaises(IncompleteReceipt): self.read()
                self.rows[1][key] = before

    def test_only_numeric_zero_is_success(self):
        for status in (False,0.0,None,"0",1):
            with self.subTest(status=status):
                self.rows[1]["details"]["exit_status"] = status
                with self.assertRaises(IncompleteReceipt): self.read()

    def test_return_before_issuance(self):
        self.events.reverse()
        with self.assertRaises(IncompleteReceipt): self.read()

    def test_extra_tool_action_in_same_turn(self):
        self.rows.append(dict(self.rows[0],id="extra",details={"provider_call_id":"unexpected","tool":"shell"}))
        with self.assertRaises(IncompleteReceipt): self.read()

    def test_native_refusal_fails_acceptance(self):
        text = "Error: shell wall unavailable"
        self.rows[1].update(outcome="refused",content=self.rows[0]["content"]+"\n← "+text)
        self.rows[1]["details"].update(exit_status=None,reason_code="SHELL_WALL_UNAVAILABLE")
        self.events[1]["result"]=[text]
        with self.assertRaises(UnavailableShell): self.read()
        self.events[1]["result"]=["wrong result"]
        with self.assertRaises(IncompleteReceipt): self.read()

    LINK_TEXT = ("Error: the shell did not run: the credential location /home/u/.config/gcloud is a link to "
                 "/home/u/vault/gcloud-real, and the shell may change the folder that link is in, so one command could "
                 "remove or rename the link and the next could read /home/u/vault/gcloud-real. To fix it, put a real "
                 "folder at /home/u/.config/gcloud in place of the link.")

    def link_refusal(self, text=None):
        text = text or self.LINK_TEXT
        self.rows[1].update(outcome="refused",content=self.rows[0]["content"]+"\n← "+text)
        self.rows[1]["details"].update(exit_status=None,reason_code="SHELL_CREDENTIAL_LOCATION_LINK")
        self.events[1]["result"]=[text]

    def test_link_refusal_is_a_refusal_of_its_own_kind(self):
        # N22 r8-1: refused before execution, and NOT the unavailable shell the disabled-launcher arms look for.
        self.link_refusal()
        try:
            self.read()
        except UnavailableShell:
            self.fail("a link refusal was read as an unavailable shell")
        except IncompleteReceipt as exc:
            self.fail(f"a link refusal was read as an invalid receipt: {exc}")
        except Exception as exc:
            self.assertEqual(type(exc).__name__, "CredentialLinkShell")
            self.assertIn("before execution", str(exc))
        else:
            self.fail("a link refusal was read as a served shell")

    def test_link_refusal_must_say_its_sentence(self):
        self.link_refusal("Error: something else")
        with self.assertRaisesRegex(IncompleteReceipt, "inconsistent link refusal"): self.read()


if __name__ == "__main__":
    unittest.main()
