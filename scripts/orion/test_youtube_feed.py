import tempfile
import time
import subprocess
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch
from youtube_account import folder, new_profile, profile, ADDONS, handle_request, LOGIN_URL
from youtube_feed import notice, collect, HOME_PAGE, BELL_OPEN, BELL_PAGE
from timeline import Timeline, audio_actions
from public_audio import needs_login


class AccountTests(unittest.TestCase):
    @patch("youtube_account.extensions_ok",return_value=True)
    @patch("youtube_account.subprocess.Popen")
    def test_voice_login(self,popup,addons):
        empty=Path("test")
        window=popup.return_value
        window.poll.return_value=None
        window.wait.side_effect=subprocess.TimeoutExpired("Firefox",.7)
        request={"scope":"sign_in","id":"A"*26,"until":int(time.time())+9}
        for invalid in [dict(request,url="https://example.net"),dict(request,until=0),
                        dict(request,scope="signin"),dict(request,until=None)]:
            self.assertEqual(handle_request(empty,empty,invalid,None)[0],{"error":"busy"})
        popup.assert_not_called()
        result,active=handle_request(empty,empty,request,None)
        self.assertTrue(result["opened"])
        self.assertEqual(popup.call_args.args[0][-1],LOGIN_URL)
        self.assertNotIn("SSH_AUTH_SOCK",popup.call_args.kwargs["env"])
        self.assertEqual(handle_request(empty,empty,request,active)[0],{"error":"busy"})
        popup.assert_called_once()

    def test_anonymous_export_is_not_an_account(self):
        import public_audio
        with patch.object(public_audio, "sponsor_data", side_effect=AssertionError("network")):
            result = public_audio.resolve({"id":"abcdefghijk","session":
                    "# Netscape HTTP Cookie File\n.youtube.com\tTRUE\t/\tTRUE\t0\tEXAMPLE\tfixture\n"})
        self.assertEqual(result, {"failure":"login"})

    def test_public_sign_in(self):
        self.assertTrue(needs_login(Exception("Sign in to confirm you’re not a bot")))
        self.assertFalse(needs_login(Exception("format unavailable")))
        self.assertFalse(needs_login(Exception("connection timed out")))

    def test_video_only(self):
        def row(text):
            return dict(msg=text,pieces=[],video="abcdefghijkl"[:11],age="вчера")
        self.assertIsNone(notice(row("Свежий комментарий к ролику")))
        self.assertIsNone(notice(row("Вам ответили на комментарий: нажмите на ссылку")))
        v=notice(row("Новое видео на канале Пример: Выпуск 1"))
        self.assertEqual((v["kind"],v["channel"],v["title"]),("upload","Пример","Выпуск 1"))
        self.assertEqual(notice(row("Recommended: Sample"))["kind"],"suggestion")
        self.assertEqual(notice(row("Channel uploaded: New"))["channel"],"Channel")
        v=notice(dict(**{**row("Новое видео на канале «А: Б»: Выпуск"),"pieces":["Новое видео на канале «","А: Б","»: ","Выпуск"]}))
        self.assertEqual(v["channel"],"А: Б")

    @patch("youtube_feed.time.sleep")
    def test_home_does_not_open_bell(self,sleep):
        class Fake:
            session="/"
            def request(self,method,path,body):
                if "script" not in body:return
                if body["script"]==HOME_PAGE:return [{}]*6
                raise AssertionError("bell accessed")
        self.assertFalse(collect(Fake(),"home")["bell_ok"])

    def test_isolated_owner(self):
        with tempfile.TemporaryDirectory() as name:
            path=Path(name)
            extensions=path/"profile"/"extensions"
            extensions.mkdir(parents=True)
            for x in ADDONS:(extensions/(x+".xpi")).write_bytes(b"fixture")
            (path/"profile"/"cookies.sqlite").write_text("never copy")
            a=SimpleNamespace(player=path,host="station1",port=2222)
            b=SimpleNamespace(player=path,host="station2",port=2222)
            self.assertNotEqual(folder(a),folder(b))
            p=new_profile(a)
            self.assertEqual(profile(a),p)
            self.assertFalse((p/"cookies.sqlite").exists())
            self.assertNotEqual(new_profile(a),p)
            self.assertNotEqual(new_profile(b),p)

    def test_ad_chapters_and_muted_promo(self):
        tags=audio_actions([dict(category="sponsor",segment=[17,22],actionType="mute"),
                            dict(category="intro",segment=[24,32],actionType="mute")])
        tl=Timeline(600,["00:00 Начало","00:45 Реклама","01:22 Раунд 1",
                         "02:00 Спонсор выпуска — Пример","02:40 Раунд 2",
                         "03:10 Реклама в кино","04:00 Реклама — куплет 2",
                         "04:40 Рекламный блок"],tags)
        for a,b in [(18,22),(25,25),(48,82),(82,82),(132,160),(197,197),(241,241),(285,285)]:
            self.assertEqual(tl.after_skips(a),b)
        self.assertFalse(Timeline(600,["00:00 Реклама","08:00 Куплет"]).skip)

    def test_promo_and_performance(self):
        marks=["00:00 Вступление","00:12 Раунд 1","01:20 Куплет"]
        seg=lambda cat,a,b: dict(category=cat,segment=[a,b],actionType="skip")
        t=Timeline(300,marks,[seg("sponsor",50,55),seg("music_offtopic",15,25),
                              seg("filler",90,130),seg("selfpromo",64,70),seg("interaction",71,73)])
        self.assertEqual(t.after_skips(0),12)
        for a,b in [(51,55),(65,70),(71,73),(17,17),(91,91)]:
            self.assertEqual(t.after_skips(a),b)
