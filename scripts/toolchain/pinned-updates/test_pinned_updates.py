import json
from pathlib import Path
import subprocess
import unittest
from unittest.mock import patch

import pinned_updates as updates


BEFORE_SHA = "a" * 40
AFTER_SHA = "b" * 40
BEFORE_DIGEST = "sha256:" + "c" * 64
AFTER_DIGEST = "sha256:" + "d" * 64
ACTION = {"kind": "actions", "old": "owner/action@v2.0.0", "before": BEFORE_SHA,
          "new": "owner/action@v2.2.0", "identity": AFTER_SHA}
IMAGE = {"kind": "images", "old": "example:1.0.0-alpine", "before": BEFORE_DIGEST,
         "new": "example:1.2.0-alpine", "identity": AFTER_DIGEST}


class PinnedUpdatesTest(unittest.TestCase):
    def setUp(self):
        self.locks = {"actions": {ACTION["old"]: BEFORE_SHA}, "images": {IMAGE["old"]: BEFORE_DIGEST}}
        mock = patch.object(updates, "lock_entries", side_effect=self.locks.__getitem__)
        self.addCleanup(mock.stop)
        mock.start()

    def test_candidate_stays_in_track(self):
        tags = ["v3.0.0", "v2.9.0-rc1", "v2.9", "v2.10.0", "v2.9.0", "2.11.0"]
        self.assertEqual(updates.latest_in_track("v2.1.0", tags), "v2.10.0")
        self.assertEqual(updates.latest_in_track("v2", tags), "v2")
        self.assertEqual(updates.latest_in_track("1.0-alpine", ["1.2", "1.1-alpine"]), "1.1-alpine")

    def test_registry_list_failure_keeps_digest_discovery(self):
        failures = []
        inspection = subprocess.CompletedProcess([], 0, f"Digest: {AFTER_DIGEST}\n")
        with patch.object(updates, "image_tags", side_effect=OSError), \
                patch.object(updates, "run", return_value=inspection) as run:
            self.assertEqual(updates.image_candidate("example", "1.0", failures),
                             ("example:1.0", AFTER_DIGEST))
        self.assertEqual(run.call_args.args[-1], "example:1.0")
        self.assertEqual(len(failures), 1)

    def test_discovery_fails_when_there_is_nothing_to_check(self):
        self.locks.update(actions={}, images={})
        with patch.dict("os.environ", {"GITHUB_STEP_SUMMARY": ""}), \
                self.assertRaisesRegex(ValueError, "1件も"):
            updates.discover()

    def test_discovery_without_updates_reports_an_empty_plan(self):
        current = {ACTION["old"]: (ACTION["old"], BEFORE_SHA), IMAGE["old"]: (IMAGE["old"], BEFORE_DIGEST)}
        with patch.dict("os.environ", {"GITHUB_STEP_SUMMARY": ""}), \
                patch.object(updates, "candidate_for", side_effect=lambda kind, old, failures: current[old]), \
                patch("builtins.print") as output:
            updates.discover()
        output.assert_called_once_with("[]")

    def test_plan_requires_exact_existing_identity_and_source(self):
        for item in [ACTION | {"before": AFTER_SHA},
                     ACTION | {"new": "other/action@v2.2.0"},
                     ACTION | {"new": "owner/action@v2.2.0'"},
                     IMAGE | {"identity": "latest"}]:
            with self.subTest(item=item), self.assertRaises(ValueError):
                updates.read_plan(json.dumps([item]))

    def test_runtime_version_requires_existing_sync_workflow(self):
        self.locks["images"] = {"python:3.14.9-slim": BEFORE_DIGEST}
        runtime = IMAGE | {"old": "python:3.14.9-slim", "new": "python:3.14.11-slim"}
        with self.assertRaisesRegex(ValueError, "sync-versions"):
            updates.read_plan(json.dumps([runtime]))

    def test_selected_target_cannot_change_an_unselected_existing_pin(self):
        self.locks["actions"][ACTION["new"]] = BEFORE_SHA
        with self.assertRaisesRegex(ValueError, "未承認"):
            updates.read_plan(json.dumps([ACTION]))
        existing = ACTION | {"old": ACTION["new"]}
        updates.read_plan(json.dumps([ACTION, existing]))

    def test_rewrite_preserves_unselected_references_and_subpaths(self):
        groups, _ = updates.read_plan(json.dumps([ACTION, IMAGE]))
        used = {"actions": set(), "images": set()}
        source = (
            f"  - uses: owner/action/init@{BEFORE_SHA} # v2.0.0\n"
            f"  - uses: owner/action/init@{BEFORE_SHA} # v1.0.0\n"
            f"    image: example:1.0.0-alpine@{BEFORE_DIGEST}\n"
        )
        with patch.object(Path, "read_text", return_value=source):
            _, result = updates.rewrite(Path(".github/workflows/example.yaml"), groups, used)
        self.assertIn(f"owner/action/init@{BEFORE_SHA} # v2.2.0", result)
        self.assertIn(f"owner/action/init@{BEFORE_SHA} # v1.0.0", result)
        self.assertIn(f"example:1.2.0-alpine@{BEFORE_DIGEST}", result)
        self.assertEqual(used, {"actions": {ACTION["old"]}, "images": {IMAGE["old"]}})

    def test_both_pin_tools_receive_only_the_approved_candidates(self):
        files = [Path(".github/workflows/example.yaml"), Path("docker/server/Dockerfile")]
        source = ["uses: owner/action@" + BEFORE_SHA + " # v2.0.0\n",
                  "FROM example:1.0.0-alpine@" + BEFORE_DIGEST + "\n"]
        with patch.object(Path, "glob", side_effect=[[files[0]], [], [files[1]], []]), \
                patch.object(Path, "rglob", return_value=[]), \
                patch.object(Path, "read_text", side_effect=source), \
                patch.object(Path, "write_text"), patch.object(updates, "run") as run:
            updates.prepare(json.dumps([ACTION, IMAGE]))
        args = [call.args for call in run.call_args_list]
        self.assertEqual(args[0], ("make", "pin-actions-check", "pin-images-check"))
        self.assertIn("PIN_ACTIONS_EXPECT=owner/action@v2.2.0=" + AFTER_SHA, args[1])
        self.assertIn("PIN_ACTIONS_MIN_AGE_DAYS=14", args[1])
        self.assertIn("PIN_IMAGES_EXPECT=example:1.2.0-alpine=" + AFTER_DIGEST, args[3])
        self.assertEqual(args[-1], args[0])

    def test_resolver_failure_stops_preparation(self):
        source = f"uses: owner/action@{BEFORE_SHA} # v2.0.0\n"
        with self.assertRaises(subprocess.CalledProcessError), \
                patch.object(Path, "glob", side_effect=[[Path(".github/workflows/example.yaml")], [], [], []]), \
                patch.object(Path, "rglob", return_value=[]), \
                patch.object(Path, "read_text", return_value=source), \
                patch.object(Path, "write_text"), \
                patch.object(updates, "run", side_effect=[None, subprocess.CalledProcessError(1, "make")]) as run:
            updates.prepare(json.dumps([ACTION]))
        self.assertEqual(run.call_count, 2)
