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
extern const char *vosk_recognizer_final_result(VoskRecognizer *);
extern const char *vosk_recognizer_partial_result(VoskRecognizer *);
extern void vosk_recognizer_set_words(VoskRecognizer *,int);
// Only recognize a complete stop command. Never emit text, samples or partials.
// Include common confusable words and negations so the decoder can reject them.
static const char grammar[] =
    "[\"заверши голосовой сеанс\",\"закончи голосовой сеанс\","
    "\"закрой голосовой чат\",\"не заверши сеанс\",\"не заканчивай разговор\","
    "\"заверши чат\",\"не заверши чат\",\"как завершить чат\","
    "\"повтори фразу заверши чат\",\"что значит заверши чат\","
    "\"как завершить голосовой сеанс\",\"хочу продолжить разговор\","
    "\"скажи сколько сейчас времени\",\"расскажи мне что ты знаешь\","
    "\"да нет привет хорошо почему мы ещё сегодня сейчас\","
    "\"включи свет выключи музыку громче дальше давай поговорим\","
    "\"закончи разговор\",\"повтори фразу\",\"пожалуйста\",\"[unk]\"]";

// Vosk can group the end of a reply and the next command in one result.
// Split only at a measured pause before an imperative. Refuse negations
// and quoted commands even when there is a pause after their introduction.
static int number(const char *obj, const char *limit, const char *key, double *value) {
    const char *p = strstr(obj, key);
    if (!p || p >= limit || !(p = strchr(p, ':')) || p >= limit) return 0;
    char *end;
    *value = strtod(++p, &end);
    return end > p && end <= limit && *value >= 0.0 && *value < 1e9;
}

static int matches(const char *json) {
    if (!json) return 0;
    const char *p = strstr(json, "\"result\"");
    if (!p || !(p = strchr(p, '['))) return 0;
    const char *limit = strstr(p, "\"text\"");
    if (!limit) return 0;
    char phrase[192] = "";
    size_t used = 0;
    double prev = -1, protected_until = -1;
    int confident = 1;
    while ((p = strchr(p, '{')) && p < limit) {
        const char *end = strchr(p, '}');
        double conf, start, stop;
        if (!end || end >= limit || !number(p, end, "\"conf\"", &conf) ||
            !number(p, end, "\"start\"", &start) || !number(p, end, "\"end\"", &stop) ||
            stop < start || conf > 1.0) return 0;
        const char *s = strstr(p, "\"word\"");
        if (!s || s >= end || !(s = strchr(s, ':')) || !(s = strchr(s, '"'))) return 0;
        const char *q = strchr(++s, '"');
        if (!q || q >= end || q == s || q-s >= 64) return 0;
        char word[64];
        memcpy(word, s, q-s);
        word[q-s] = 0;
        if (start - prev >= 0.32 && start > protected_until &&
            (!strcmp(word,"заверши") || !strcmp(word,"закрой") ||
             !strcmp(word,"закончи") || !strcmp(word,"пожалуйста"))) {
            used = 0;
            confident = 1;
        }
        if (!strcmp(word, "не") || !strcmp(word, "повтори") || !strcmp(word, "скажи") ||
            !strcmp(word, "фразу") || !strcmp(word, "значит"))
            protected_until = stop + 1.5;
        if (conf < 0.78) confident = 0;
        if (used + 1 + strlen(word) < sizeof phrase) {
            if (used) phrase[used++] = ' ';
            strcpy(phrase + used, word);
            used += strlen(word);
        } else {
            confident = 0;
        }
        prev = stop;
        p = end + 1;
    }
    if (!confident || !used) return 0;
    const char prefix[] = "пожалуйста ", suffix[] = " пожалуйста";
    if (used >= sizeof suffix - 1 && !strcmp(phrase + used - (sizeof suffix - 1), suffix))
        phrase[used - (sizeof suffix - 1)] = 0;
    const char *cmd = phrase;
    if (!strncmp(cmd, prefix, sizeof prefix - 1)) cmd += sizeof prefix - 1;
    return !strcmp(cmd, "заверши чат") || !strcmp(cmd, "заверши голосовой сеанс") ||
           !strcmp(cmd, "закончи голосовой сеанс") || !strcmp(cmd, "закрой голосовой чат");
}

// Ask Vosk to finalize after 400 ms of relative quiet following a likely
// command. Never stop on partial text. Keep its default endpoint in noise.
static int quiet_after_speech(const int16_t *samples, uint64_t energy[12]) {
    uint64_t sum = 0, peak = 0, tail = 0;
    for (int i = 0; i < 1600; i++) sum += (int32_t)samples[i] * samples[i];
    memmove(energy, energy+1, 11*sizeof *energy);
    energy[11] = sum;
    for (int i = 0; i < 8; i++) if (energy[i] > peak) peak = energy[i];
    for (int i = 8; i < 12; i++) if (energy[i] > tail) tail = energy[i];
    return peak > 0 && tail * 50 < peak;
}

int main(void) {
    vosk_set_log_level(-1);
    VoskModel *model = vosk_model_new("model");
    if (!model) return 2;
    VoskRecognizer *r = vosk_recognizer_new_grm(model, 16000, grammar);
    if (!r) return 2;
    vosk_recognizer_set_words(r, 1);
    int16_t buf[1600]; // 100 ms of 16 kHz mono S16_LE
    uint64_t energy[12] = {0};
    while (fread(buf, 1, sizeof buf, stdin) == sizeof buf) {
        int final = vosk_recognizer_accept_waveform(r, (const char *)buf, sizeof buf);
        if (final < 0) return 2;
        const char *result = NULL;
        if (final) {
            result = vosk_recognizer_result(r);
        } else if (quiet_after_speech(buf, energy)) {
            const char *part = vosk_recognizer_partial_result(r);
            if (part && (strstr(part, "заверши чат") || strstr(part, "голосовой")))
                result = vosk_recognizer_final_result(r);
        }
        if (result) memset(energy, 0, sizeof energy);
        if (matches(result)) {
            if (puts("stop") < 0 || fflush(stdout)) return 2;
        }
    }
    vosk_recognizer_free(r);
    vosk_model_free(model);
    return ferror(stdin) ? 2 : 0;
}
