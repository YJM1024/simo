import json
import pathlib
import unittest

import current_session_replay as replay


class CurrentSessionReplayTests(unittest.TestCase):
    def test_original_conditions_survive_both_prerequisite_changes(self):
        root = pathlib.Path(__file__).resolve().parents[1]
        for stem in replay.SIGNED_HASHES:
            original = (root / (stem + ".ps1")).read_bytes()
            generated, mapping = replay.prepare(stem, original)
            for item in mapping:
                self.assertEqual(original.splitlines()[item["sourceLine"] - 1],
                                 generated.splitlines()[item["replayLine"] - 1])
            with self.assertRaises(ValueError):
                replay.prepare(stem, original + b"# another revision")

    def test_known_boundary_needs_all_original_prefix_checks_and_specific_error(self):
        for stem, prefix in replay.BEFORE_LINES.items():
            inventory = json.loads((pathlib.Path(__file__).parent / "旧评估逐断言.json").read_text(encoding="utf-8"))
            assertions = inventory["files"]["evals/" + stem + ".ps1"]["assertions"]
            rows = [{"sourceLine": x["line"], "result": "passed" if x["line"] in prefix else "not-observed"}
                    for x in assertions]
            details = {"status": "failed", "exitCode": 1, "conditions": rows}
            stderr = json.dumps({"code": replay.BLOCK_CODE[stem]})
            self.assertTrue(replay.expected_original_boundary(stem, details, stderr))
            self.assertFalse(replay.expected_original_boundary(stem, details, '"code":"wrong"'))
            rows[-1]["result"] = "failed"
            self.assertFalse(replay.expected_original_boundary(stem, details, stderr))

    def test_team_provenance_requires_different_actual_readers_both_reading_the_same_message(self):
        before = dict(action="private-team-read", phase="before-restart", teamId="team", sessionId="one",
                      memberRole="sender", source="team.create.data.members", sentMessageId="msg",
                      readStatus=200, unscopedStatus=403, unscopedCode="TEAM_ACCESS_DENIED")
        after = {**before, "phase": "after-restart", "memberRole": "recipient", "sessionId": "two"}

        def valid(second):
            recorded = "\n".join(replay.MARKER + json.dumps(item) for item in (before, second))
            return replay.identities(replay.TEAM, recorded)[1]

        self.assertTrue(valid(after))
        for change in ({"sessionId": "one"}, {"sentMessageId": "different"}, {"unscopedStatus": 200}):
            self.assertFalse(valid({**after, **change}))
