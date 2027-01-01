import unittest

from verify import compare


class ReplayTest(unittest.TestCase):
    def test_only_the_attribution_may_change(self):
        def capture(reason):
            step = {"action": "queue: deliver", "why": reason}
            return {"decisions": [step], "exit": 0, "verdict": "pass", "inputs": {}}

        for prefix in ("simulation, ", "local HTTP, ", ""):
            old = capture(prefix + "single, rows=1")
            compare(old, capture(prefix + "adapter-reported effects, single, rows=1"))
            with self.assertRaisesRegex(ValueError, "First different decision 0"):
                compare(old, capture(prefix + "adapter-reported effects, single, rows=2"))
