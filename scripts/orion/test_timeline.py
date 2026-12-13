import unittest

from timeline import Timeline, digits, public_times


def tag(start,end,category,action="skip",title=""):
    return {"segment":[start,end],"category":category,"actionType":action,"description":title}


class TimelineTest(unittest.TestCase):
    def setUp(self):
        self.battle=Timeline(1100,[
            "00:00 Intro","01:30 Round 1 A","03:20 Round 1 B","05:10 Round 2 A",
            "07:40 Round 2 B","10:10 Round 3 A","11:48 AM Round 3 B",
            "2:05 PM JUDGING","5:20 PM Interview",
        ], [tag(5,55,"selfpromo"),tag(90,175,"music_offtopic"),tag(211,261,"filler")])

    def test_round_vs_turn(self):
        for command,position,expected in [
            ("следующий раунд",120,310),
            ("следующее выступление",120,200),
            ("на начало раунда",244,200),
            ("перемотай на второй раунд",630,310),
            ("на начало музыки",630,90),
            ("на начало баттла",240,90),
            ("перейди к судейству",150,845),
            ("к интервью",150,1040),
            ("предыдущий раунд",492,90),
        ]:
            with self.subTest(command=command):
                self.assertEqual(self.battle.choose(command,position),("moved",expected))
        self.assertEqual(self.battle.choose("на начало куплета",320),("missing",None))

    def test_time(self):
        for command,value in [
            ("перемотай на 2:35",155),("перемотай на минуту вперед",160),
            ("назад на тридцать пять секунд",65),("вперед на полминуты",130),
            ("отмотай на три минуты",0),("перемотай на отметку 5 минут 12 секунд",312),
            ("на пятую минуту",300),("начни сначала",0),
        ]:
            with self.subTest(command=command):
                self.assertEqual(self.battle.choose(command,100),("moved",value))
        self.assertEqual(self.battle.choose("перемотай на 2:00:00",10),("range",None))

    def test_conservative_skip(self):
        self.assertEqual(self.battle.after_skips(0),90)
        self.assertEqual(self.battle.after_skips(100),100)
        self.assertEqual(self.battle.after_skips(216),216)
        song=Timeline(200,[],[tag(0,20,"music_offtopic"),tag(18,30,"intro"),tag(98,100,"interaction"),
                              tag(150,160,"preview"),tag(173,180,"filler"),tag(190,200,"outro")])
        for a,b in [(0,30),(19,30),(99,100),(102,102),(154,160),(175,180),(195,200)]:
            self.assertEqual(song.after_skips(a),b)
        self.assertEqual(song.choose("на начало песни",55),("moved",30))

    def test_verse(self):
        t=Timeline(320,["00:00 Заставка","00:32 Первый куплет","01:42 Припев","02:00 Куплет 2"],
                   [tag(32,54,"music_offtopic"),tag(120,147,"filler")])
        self.assertEqual(t.after_skips(0),32)
        self.assertEqual(t.after_skips(126),126)
        self.assertEqual(t.choose("на начало куплета",140),("moved",120))
        self.assertEqual(t.choose("на первый куплет",140),("moved",32))
        self.assertEqual(t.choose("на второй куплет",40),("moved",120))
        self.assertEqual(t.choose("следующий припев",40),("moved",102))

    def test_invalid_and_overlapping(self):
        t=Timeline(100,["00:00 Глава 1","00:25 Глава 2"],[
            tag(0,95,"sponsor"),tag(-1,15,"sponsor"),tag(5,12,"sponsor","mute"),
            tag(45,70,"chapter","chapter","Куплет"),tag(25,41,"chapter","chapter","Повтор"),
            tag(34,34,"poi_highlight","poi"),{"oops":None},
            {**tag(50,60,"sponsor"),"videoDuration":1500}])
        self.assertEqual(len(t.marks),3)
        self.assertFalse(t.skip)
        self.assertEqual(t.choose("на самое интересное",0),("moved",34))
        self.assertEqual(public_times("https://example.org/"),[])


if __name__=="__main__":
    unittest.main()
