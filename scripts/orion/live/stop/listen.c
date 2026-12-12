#include <stdio.h>
#include <stdlib.h>
#include <stdint.h>
#include <string.h>
typedef struct VoskModel VoskModel;
typedef struct VoskRecognizer VoskRecognizer;
extern VoskModel *vosk_model_new(const char *);
extern void vosk_model_free(VoskModel *);
extern void vosk_set_log_level(int);
extern VoskRecognizer *vosk_recognizer_new_grm(VoskModel *,float,const char *);
extern void vosk_recognizer_free(VoskRecognizer *);
extern int vosk_recognizer_accept_waveform(VoskRecognizer *,const char *,int);
extern const char *vosk_recognizer_result(VoskRecognizer *);
extern void vosk_recognizer_set_words(VoskRecognizer *,int);
// Only recognize a complete stop command. Never emit text, samples or partials.
// Include common confusable words and negations so the decoder can reject them.
static const char grammar[] =
    "[\"заверши голосовой сеанс\",\"закончи голосовой сеанс\","
    "\"закрой голосовой чат\",\"не заверши сеанс\",\"не заканчивай разговор\","
    "\"как завершить голосовой сеанс\",\"хочу продолжить разговор\","
    "\"скажи сколько сейчас времени\",\"расскажи мне что ты знаешь\","
    "\"да нет привет хорошо почему мы ещё сегодня сейчас\","
    "\"включи свет выключи музыку громче дальше давай поговорим\","
    "\"закончи разговор\",\"повтори фразу\",\"пожалуйста\",\"[unk]\"]";

static int matches(const char *json) {
    // Vosk 0.3.45 emits a single text field and a confidence per word.
    const char *p = strstr(json, "\"text\"");
    if (!p || !(p = strchr(p, ':')) || !(p = strchr(p, '"'))) return 0;
    const char *end = strchr(++p, '"');
    if (!end || end - p > 192) return 0;
    const char prefix[] = "пожалуйста ", suffix[] = " пожалуйста";
    if (!strncmp(p, prefix, sizeof prefix - 1)) p += sizeof prefix - 1;
    if (end - p >= (int)sizeof suffix - 1 && !memcmp(end - (sizeof suffix - 1), suffix, sizeof suffix - 1))
        end -= sizeof suffix - 1;
    const char *cmd[] = {"заверши голосовой сеанс", "закончи голосовой сеанс", "закрой голосовой чат"};
    int exact = 0;
    for (unsigned i = 0; i < sizeof cmd / sizeof cmd[0]; i++)
        if ((size_t)(end - p) == strlen(cmd[i]) && !memcmp(p, cmd[i], strlen(cmd[i]))) exact = 1;
    if (!exact) return 0;
    int count = 0;
    for (p = json; (p = strstr(p, "\"conf\"")); ) {
        if (!(p = strchr(p, ':'))) return 0;
        double c = strtod(++p, NULL);
        if (!(c >= 0.78 && c <= 1.0)) return 0;
        count++;
    }
    return count >= 3;
}

int main(void) {
    vosk_set_log_level(-1);
    VoskModel *model = vosk_model_new("model");
    if (!model) return 2;
    VoskRecognizer *r = vosk_recognizer_new_grm(model, 16000, grammar);
    if (!r) return 2;
    vosk_recognizer_set_words(r, 1);
    char buf[3200]; // 100 ms of 16 kHz mono S16_LE
    while (fread(buf, 1, sizeof buf, stdin) == sizeof buf) {
        int final = vosk_recognizer_accept_waveform(r, buf, sizeof buf);
        if (final < 0) return 2;
        if (final && matches(vosk_recognizer_result(r))) {
            if (puts("stop") < 0 || fflush(stdout)) return 2;
        }
    }
    vosk_recognizer_free(r);
    vosk_model_free(model);
    return ferror(stdin) ? 2 : 0;
}
