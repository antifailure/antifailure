"""The proof has to be able to say no, so each wrong answer is shown to it."""

import copy
import pathlib
import tempfile
import unittest

import androidproof as proof


class Answers(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.video = pathlib.Path(folder.name) / "run.mp4"
        self.video.write_bytes(b"x" * 20_000)
        self.good = {"results": [
            {"workflow": name, "outcome": {"verdict": verdict, "detail": words},
             "steps": ['Type "ada@example.test" into Email'],
             "evidence": {"video": str(self.video)}}
            for name, (verdict, words) in proof.EXPECTED.items()]}
        self.none = {"results": [
            {"workflow": name, "outcome": {"verdict": "blocked", "detail": "no emulator is attached"}}
            for name in proof.EXPECTED]}

    def result(self, report, name):
        return next(r for r in report["results"] if r["workflow"] == name)

    def test_the_right_answers_pass(self):
        self.assertEqual(proof.problems("verdicts", 1, self.good), [])
        self.assertEqual(proof.problems("blocked", 1, self.none), [])

    def test_exit_zero_is_refused(self):
        self.assertEqual(len(proof.problems("verdicts", 0, self.good)), 1)
        self.assertEqual(len(proof.problems("blocked", 0, self.none)), 1)

    def test_each_wrong_verdict_is_refused(self):
        for name in proof.EXPECTED:
            report = copy.deepcopy(self.good)
            self.result(report, name)["outcome"]["verdict"] = "blocked"
            self.assertEqual(len(proof.problems("verdicts", 1, report)), 1, name)

    def test_a_pass_with_no_emulator_is_refused(self):
        for name in proof.EXPECTED:
            report = copy.deepcopy(self.none)
            self.result(report, name)["outcome"]["verdict"] = "pass"
            self.assertEqual(len(proof.problems("blocked", 1, report)), 1, name)

    def test_blocked_for_another_reason_is_refused(self):
        self.result(self.none, "sign-in")["outcome"]["detail"] = "the disk is full"
        self.assertEqual(len(proof.problems("blocked", 1, self.none)), 1)

    def test_a_failure_for_another_reason_is_refused(self):
        self.result(self.good, "delete-account")["outcome"]["detail"] = "a timeout"
        self.assertEqual(len(proof.problems("verdicts", 1, self.good)), 1)

    def test_a_missing_workflow_is_refused(self):
        self.good["results"].pop()
        self.assertEqual(len(proof.problems("verdicts", 1, self.good)), 1)
        self.assertNotEqual(proof.problems("verdicts", 1, {}), [])

    def test_a_sign_in_that_typed_nothing_is_refused(self):
        self.result(self.good, "sign-in")["steps"] = ["Press Sign In"]
        self.assertEqual(len(proof.problems("verdicts", 1, self.good)), 1)

    def test_something_left_behind_is_refused(self):
        self.result(self.good, "long-list")["outcome"]["detail"] = "The run could not undo everything it did."
        self.assertEqual(len(proof.problems("verdicts", 1, self.good)), 1)

    def test_a_missing_or_empty_recording_is_refused(self):
        self.result(self.good, "sign-in")["evidence"] = {}
        self.assertEqual(len(proof.problems("verdicts", 1, self.good)), 1)
        self.video.write_bytes(b"")
        self.assertEqual(len(proof.problems("verdicts", 1, self.good)), len(proof.EXPECTED))


if __name__ == "__main__":
    unittest.main()
