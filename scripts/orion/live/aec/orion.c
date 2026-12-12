// Local only. Each input record is 10 ms of mic followed by 10 ms of playback.
// No access to files, network or audio devices.
#include <stdio.h>
#include <stdint.h>
#include <speex/speex_echo.h>
#include <speex/speex_preprocess.h>

enum { N=160 };
int main(void) {
 int rate=16000;
 SpeexEchoState *echo=speex_echo_state_init(N, 3200);
 if(!echo) return 1;
 speex_echo_ctl(echo,SPEEX_ECHO_SET_SAMPLING_RATE,&rate);
 SpeexPreprocessState *pre=speex_preprocess_state_init(N, rate);
 if(!pre) return 2;
 speex_preprocess_ctl(pre,SPEEX_PREPROCESS_SET_ECHO_STATE,echo);
 int noise=-12, suppression=-50, overlap=-15;
 speex_preprocess_ctl(pre,SPEEX_PREPROCESS_SET_NOISE_SUPPRESS,&noise);
 speex_preprocess_ctl(pre,SPEEX_PREPROCESS_SET_ECHO_SUPPRESS,&suppression);
 speex_preprocess_ctl(pre,SPEEX_PREPROCESS_SET_ECHO_SUPPRESS_ACTIVE,&overlap);
 int16_t input[2*N], clean[N];
 while (fread(input,sizeof(input),1,stdin)==1) {
   speex_echo_cancellation(echo,input,input+N,clean);
   speex_preprocess_run(pre,clean);
   if (fwrite(clean,sizeof(clean),1,stdout)!=1 || fflush(stdout)) return 3;
 }
 speex_preprocess_state_destroy(pre);
 speex_echo_state_destroy(echo);
 return ferror(stdin)?4:0;
}
