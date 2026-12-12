from copy import deepcopy
from pathlib import Path
import re
from tempfile import TemporaryDirectory
import unittest

from bench import cases, summarize
from manage import update
from rules import ANCHOR, RULES


def matches(rule, text):
    match = rule["match"]
    excluded = any(term in text.lower() for term in match.get("contains_none", []))
    return not excluded and bool(re.search(match["regex"], text, re.IGNORECASE))


class Phrases(unittest.TestCase):
    def test_failed_classifier_is_not_a_pass(self):
        row = dict(text="test", elapsed_ms=8000, expected="yandex", route="yandex",
                   source="classifier_error", rule="")
        self.assertEqual(summarize([row]), 1)
        self.assertEqual(summarize([dict(row, source="rule")]), 0)

    def test_examples(self):
        for target, text in cases(extended=True):
            with self.subTest(text=text):
                hits = [rule["route"] for rule in RULES if matches(rule, text)]
                self.assertIn(hits, [[], [target]])

    def test_intents(self):
        for route, texts in {
            "yandex": [
                "Дальше", "Алиса, дальше!", "дальше, пожалуйста",
                "Алиса, а кто это поёт?", "А с какого альбома этот трек?",
                "эта песня из какого альбома", "Подскажи, что за группа?",
                "КАКОЙ АЛЬБОМ СЕЙЧАС ИГРАЕТ?", "Установи громкость на 7",
                "поставь предыдущую композицию", "Убери лайк этому треку",
                "выключи глаза", "скажи, что звучит?",
            ],
            "llm": [
                "Порекомендуй трек для пробежки", "Что такое подсветка?",
                "Как устроен таймер?", "Чем отличаются лампочки?",
                "Кто исполняет трек Enjoy the Silence?", "Как настроить свет в прихожей?",
            ],
            None: [
                "что дальше?", "расскажи дальше", "читай дальше",
                "спроси нейросеть какой это альбом", "поставь будильник на завтра",
                "выключи свет в комнате", "покажи погоду", "переключи радио",
                "Расскажи про альбом, который сейчас играет", "Почему завтра дождь?",
                "какой это альбом по счёту у группы", "поставь песню с сайта",
                "Какая сейчас температура?", "Что такое время на моём таймере сегодня?",
                "включи песню с YouTube", "что играет в кинотеатрах",
                "Назови альбом, где есть песня One", "как работает мой таймер",
                "кто поёт песню которая звучит", "посоветуй музыку и включи её",
                "объясни как работает радио и поставь таймер", "скажи шёпотом привет",
                "как называется этот трек у группы Queen", "не позвони маме",
            ],
        }.items():
            for text in texts:
                with self.subTest(text=text):
                    self.assertEqual([r["route"] for r in RULES if matches(r, text)],
                                     [] if route is None else [route])


class PanelStub:
    def __init__(self):
        self.rules = [{"name": "earlier"}, {"name": ANCHOR}, {"name": "yandex_services"}]
        self.revision = 1
        self.fail_once = None

    def call(self, endpoint, data=None):
        if endpoint == "routing":
            return dict(active={"rules": deepcopy(self.rules)}, saved={"rules": deepcopy(self.rules)},
                        active_revision=self.revision, saved_revision=self.revision, pending=False)
        if endpoint == "routing/preview":
            return {"matched": matches(data["rule"], data["text"])}
        if endpoint != "routing/rule" or data["expected_revision"] != self.revision:
            raise RuntimeError("unexpected call or stale revision")
        if self.fail_once == self.revision:
            self.fail_once = None
            raise RuntimeError("simulated failure")
        if data["action"] == "upsert":
            index = next(i for i, r in enumerate(self.rules) if r["name"] == data["before"])
            self.rules.insert(index, data["rule"])
        else:
            self.rules = [r for r in self.rules if r["name"] != data["name"]]
        self.revision += 1
        return dict(status="applied", routing_revision=self.revision)


class Profile(unittest.TestCase):
    def setUp(self):
        self.panel = PanelStub()
        self.base = deepcopy(self.panel.rules)
        folder = TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.root = Path(folder.name)

    def test_reversible(self):
        update(self.panel, True, self.root / "install")
        self.assertEqual(self.panel.rules, self.base[:1] + RULES + self.base[1:])
        update(self.panel, True, self.root / "install")
        self.assertEqual(self.panel.revision, 1 + len(RULES))
        update(self.panel, False, self.root / "remove")
        self.assertEqual(self.panel.rules, self.base)

    def test_upgrade_three_rules(self):
        self.panel.rules[1:1] = deepcopy(RULES[:3])
        update(self.panel, True, self.root / "install")
        self.assertEqual(self.panel.rules, self.base[:1] + RULES + self.base[1:])
        self.assertEqual(self.panel.revision, 2)

    def test_restore_partial_change(self):
        self.panel.fail_once = 3
        with self.assertRaisesRegex(RuntimeError, "simulated failure"):
            update(self.panel, True, self.root / "install")
        self.assertEqual(self.panel.rules, self.base)

    def test_restore_partial_remove(self):
        update(self.panel, True, self.root / "install")
        installed = deepcopy(self.panel.rules)
        self.panel.fail_once = self.panel.revision + 1
        with self.assertRaisesRegex(RuntimeError, "simulated failure"):
            update(self.panel, False, self.root / "remove")
        self.assertEqual(self.panel.rules, installed)

    def test_stale_revision(self):
        class EditingPanel(PanelStub):
            def call(self, endpoint, data=None):
                if endpoint == "routing/rule":
                    self.revision += 1
                return super().call(endpoint, data)
        panel = EditingPanel()
        with self.assertRaisesRegex(RuntimeError, "stale revision"):
            update(panel, True, self.root / "stale")
        self.assertEqual(panel.rules, self.base)

    def test_preserve_other_edits(self):
        self.panel.rules.insert(1, dict(RULES[0], disabled=True))
        with self.assertRaisesRegex(RuntimeError, "preserving user edits"):
            update(self.panel, False, self.root / "remove")
        self.assertEqual(self.panel.revision, 1)


if __name__ == "__main__":
    unittest.main()
