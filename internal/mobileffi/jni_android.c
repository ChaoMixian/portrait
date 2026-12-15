#include <jni.h>
#include <stdint.h>
#include <stdlib.h>
extern void PortraitStart(char *);
extern void PortraitStop(void);
extern char *PortraitRequest(void);
extern char *PortraitError(void);
extern void PortraitReject(uint64_t, char *);
extern int PortraitAttachFD(uint64_t, int);

JNIEXPORT void JNICALL Java_com_wails_app_PortraitVPN_nativeStart(JNIEnv *env, jclass cls, jstring dir) {
 const char *s=(*env)->GetStringUTFChars(env,dir,0);
 if (s) { PortraitStart((char *)s); (*env)->ReleaseStringUTFChars(env,dir,s); }
}
JNIEXPORT void JNICALL Java_com_wails_app_PortraitVPN_nativeStop(JNIEnv *env, jclass cls) { PortraitStop(); }
JNIEXPORT jstring JNICALL Java_com_wails_app_PortraitVPN_nativeRequest(JNIEnv *env, jclass cls) {
 char *s=PortraitRequest(); jstring result=(*env)->NewStringUTF(env,s); free(s); return result;
}
JNIEXPORT jstring JNICALL Java_com_wails_app_PortraitVPN_nativeError(JNIEnv *env, jclass cls) {
 char *s=PortraitError(); jstring result=(*env)->NewStringUTF(env,s); free(s); return result;
}
JNIEXPORT void JNICALL Java_com_wails_app_PortraitVPN_nativeReject(JNIEnv *env, jclass cls, jlong id, jstring message) {
 const char *s=(*env)->GetStringUTFChars(env,message,0);
 if (s) { PortraitReject(id,(char *)s); (*env)->ReleaseStringUTFChars(env,message,s); }
}
JNIEXPORT jboolean JNICALL Java_com_wails_app_PortraitVPN_nativeAttach(JNIEnv *env, jclass cls, jlong id, jint fd) {
 return PortraitAttachFD(id,fd)!=0;
}
extern void PortraitRetryTUN(void);
JNIEXPORT void JNICALL Java_com_wails_app_PortraitVPN_nativeRetry(JNIEnv *env, jclass cls) { PortraitRetryTUN(); }
