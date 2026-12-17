//go:build darwin && cgo

#ifndef ALCOVE_SPEECH_DARWIN_H
#define ALCOVE_SPEECH_DARWIN_H

#include <stdint.h>
#include <stddef.h>

typedef struct AlcoveAudioCapture AlcoveAudioCapture;

// 0 = notDetermined, 1 = restricted, 2 = denied, 3 = authorized
int alcove_mic_permission_status(void);
// Blocks until the OS authorization dialog resolves; returns 1 if granted.
int alcove_mic_request_permission(void);
// Returns a newly allocated UTF-8 string of "uid\tname\n" lines (caller frees).
char *alcove_mic_list_devices(void);

// Starts 16 kHz mono 16-bit PCM capture. device_uid may be NULL or empty for default.
AlcoveAudioCapture *alcove_mic_start(const char *device_uid, uintptr_t handle_id, char **err_out);
// Stops capture. immediate=0 flushes remaining queued audio before returning.
void alcove_mic_stop(AlcoveAudioCapture *cap, int immediate);

#endif
