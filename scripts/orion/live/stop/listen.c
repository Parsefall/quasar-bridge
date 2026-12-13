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
    "\"включи наше радио поставь музыку запусти вруби на ютубе\","
    "\"станция плейлист альбом включи вк радио\","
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

// Optional, isolated second pass. Never delay the stop decoder and never
// store an utterance on disk. A busy recognizer discards the next candidate.
#include <pthread.h>
#include <stdatomic.h>
#include <unistd.h>
extern VoskRecognizer *vosk_recognizer_new(VoskModel *,float);
#define N (16000 * 9)
static struct {
    VoskModel *model;
    int16_t pcm[N];
    size_t n;
    uint8_t speaking[90];
    atomic_int busy;
} task;
static int16_t segment[N];
static size_t used_audio;
static uint8_t speaking[90];
static int speaker_active(void) {
    const char *path=getenv("ORION_OUTPUT_FLAG");
    if (!path) return 0; // synthetic harness
    char flag[12]={0};
    FILE *f=fopen(path,"r");
    if (!f) return 1;
    int active=!fgets(flag,sizeof flag,f) || strcmp(flag,"listen\n");
    fclose(f);
    return active;
}

static void *decode_command(void *arg) {
    (void)arg;
    VoskRecognizer *r=vosk_recognizer_new(task.model,16000);
    if (r) {
        vosk_recognizer_set_words(r,1);
        int rc=vosk_recognizer_accept_waveform(r,(const char*)task.pcm,task.n*2);
        const char *result=rc<0 ? NULL : vosk_recognizer_final_result(r);
        const char *first=result?strstr(result,"\"conf\""):NULL;
        const char *end=first?strchr(first,'}'):NULL;
        double confidence, start;
        const char *text=result?strstr(result,"\"text\""):NULL;
        if (end && number(first,end,"\"start\"",&start) && start<9.0 && !task.speaking[(int)(start*10)] &&
            number(first,end,"\"conf\"",&confidence) && confidence>=.78 &&
            text && (text=strchr(text,':')) && (text=strchr(text,'"'))) {
            const char *limit=strchr(++text,'"');
            if (limit && limit-text>2 && limit-text<=360 && !memchr(text,'\n',limit-text)) {
                char msg[400];
                int n=snprintf(msg,sizeof msg,"command %.*s\n",(int)(limit-text),text);
                if (n>0 && n<(int)sizeof msg) {
                    ssize_t written=write(1,msg,(size_t)n);
                    (void)written;
                }
            }
        }
        vosk_recognizer_free(r);
    }
    memset(task.pcm,0,sizeof task.pcm);
    atomic_store(&task.busy,0);
    return NULL;
}
static void consider_command(const char *json) {
    const char *txt=strstr(json,"\"text\"");
    if (!txt || used_audio>N || used_audio<8000 ||
        !(strstr(txt,"включи") || strstr(txt,"поставь") || strstr(txt,"вруби") ||
          strstr(txt,"станция") || strstr(txt,"запусти"))) return;
    if (atomic_exchange(&task.busy,1)) return;
    memcpy(task.pcm,segment,used_audio*2);
    task.n=used_audio;
    memcpy(task.speaking,speaking,sizeof speaking);
    pthread_t tid;
    if (!pthread_create(&tid,NULL,decode_command,NULL)) pthread_detach(tid);
    else {memset(task.pcm,0,sizeof task.pcm);atomic_store(&task.busy,0);}
}

int main(int argc,char **argv) {
    int commands=argc==2 && !strcmp(argv[1],"--commands");
    vosk_set_log_level(-1);
    VoskModel *model = vosk_model_new("model");
    if (!model) return 2;
    task.model=model;
    VoskRecognizer *r = vosk_recognizer_new_grm(model, 16000, grammar);
    if (!r) return 2;
    vosk_recognizer_set_words(r, 1);
    int16_t buf[1600]; // 100 ms of 16 kHz mono S16_LE
    uint64_t energy[12] = {0};
    while (fread(buf, 1, sizeof buf, stdin) == sizeof buf) {
        if (commands) {
            if(used_audio+1600<=N) {memcpy(segment+used_audio,buf,sizeof buf);speaking[used_audio/1600]=speaker_active();}
            if(used_audio<=N) used_audio+=1600;
        }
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
        if (result) {
            memset(energy, 0, sizeof energy);
            if (matches(result)) {
                if (puts("stop") < 0 || fflush(stdout)) return 2;
            } else if (commands) consider_command(result);
            if (commands) memset(segment,0,sizeof segment);
            used_audio=0;
        } else if (commands && used_audio>48000) {
            const char *part=vosk_recognizer_partial_result(r);
            if(part && strstr(part,"\"partial\" : \"\"") && used_audio<=N) {
               memmove(segment,segment+used_audio-32000,64000);
               memmove(speaking,speaking+used_audio/1600-20,20);
               memset(segment+32000,0,(N-32000)*2);
               used_audio=32000;
            }
        }
    }
    if(commands) while(atomic_load(&task.busy)) usleep(10000);
    vosk_recognizer_free(r);
    vosk_model_free(model);
    return ferror(stdin) ? 2 : 0;
}
