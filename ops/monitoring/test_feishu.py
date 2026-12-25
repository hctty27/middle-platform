import unittest
from unittest.mock import patch
from feishu import message


class FeishuTest(unittest.TestCase):
    def test_recovery_and_signing(self):
        payload = {"alerts": [
            {"status": status, "labels": {"instance": "sdk:8221", "private": "hidden"},
             "annotations": {"summary": "WAL 告警"}} for status in ("firing", "resolved")]}
        with patch("feishu.time.time", return_value=100):
            body = message(payload, "test")
        self.assertEqual(body["timestamp"], "100")
        self.assertEqual(len(body["sign"]), 44)
        self.assertIn("【恢复】", body["content"]["text"])
        self.assertIn("【告警】", body["content"]["text"])
        self.assertNotIn("hidden", str(body))
        self.assertNotIn("sign", message(payload))

    def test_label_fallback(self):
        payload = {"alerts": [{"status": "firing", "labels": {"alertname": "MPInstanceDown"}}]}
        self.assertIn("MPInstanceDown", message(payload)["content"]["text"])


if __name__ == "__main__":
    unittest.main()
