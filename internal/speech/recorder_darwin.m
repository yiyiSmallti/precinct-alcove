//go:build darwin && cgo

#import <AVFoundation/AVFoundation.h>
#import <AudioToolbox/AudioToolbox.h>
#import <CoreAudio/CoreAudio.h>
#import <Foundation/Foundation.h>
#import <stdlib.h>
#import <string.h>

#import "recorder_darwin.h"

extern void alcoveGoOnPCM(uintptr_t handle_id, int16_t *samples, int count);

#define ALCOVE_NUM_BUFFERS 4
#define ALCOVE_FRAMES_PER_BUFFER 1600 // 100ms at 16 kHz

struct AlcoveAudioCapture {
    AudioQueueRef queue;
    AudioQueueBufferRef buffers[ALCOVE_NUM_BUFFERS];
    uintptr_t handle_id;
    volatile int running;
};

static void alcove_audio_input_cb(
    void *inUserData,
    AudioQueueRef inAQ,
    AudioQueueBufferRef inBuffer,
    const AudioTimeStamp *inStartTime,
    UInt32 inNumPackets,
    const AudioStreamPacketDescription *inPacketDesc
) {
    (void)inStartTime;
    (void)inNumPackets;
    (void)inPacketDesc;
    AlcoveAudioCapture *cap = (AlcoveAudioCapture *)inUserData;
    if (!cap || !inBuffer) {
        return;
    }
    if (inBuffer->mAudioDataByteSize >= 2) {
        int count = (int)(inBuffer->mAudioDataByteSize / 2);
        alcoveGoOnPCM(cap->handle_id, (int16_t *)inBuffer->mAudioData, count);
    }
    if (cap->running) {
        AudioQueueEnqueueBuffer(inAQ, inBuffer, 0, NULL);
    }
}

int alcove_mic_permission_status(void) {
    @autoreleasepool {
        AVAuthorizationStatus st = [AVCaptureDevice authorizationStatusForMediaType:AVMediaTypeAudio];
        switch (st) {
            case AVAuthorizationStatusNotDetermined: return 0;
            case AVAuthorizationStatusRestricted:    return 1;
            case AVAuthorizationStatusDenied:        return 2;
            case AVAuthorizationStatusAuthorized:    return 3;
            default:                                 return 0;
        }
    }
}

int alcove_mic_request_permission(void) {
    @autoreleasepool {
        AVAuthorizationStatus st = [AVCaptureDevice authorizationStatusForMediaType:AVMediaTypeAudio];
        if (st == AVAuthorizationStatusAuthorized) {
            return 1;
        }
        if (st == AVAuthorizationStatusDenied || st == AVAuthorizationStatusRestricted) {
            return 0;
        }
        dispatch_semaphore_t sem = dispatch_semaphore_create(0);
        __block BOOL ok = NO;
        [AVCaptureDevice requestAccessForMediaType:AVMediaTypeAudio completionHandler:^(BOOL granted) {
            ok = granted;
            dispatch_semaphore_signal(sem);
        }];
        dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(60 * NSEC_PER_SEC)));
        return ok ? 1 : 0;
    }
}

char *alcove_mic_list_devices(void) {
    @autoreleasepool {
        NSMutableArray<AVCaptureDeviceType> *types = [NSMutableArray array];
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
#if defined(__MAC_14_0) && __MAC_OS_X_VERSION_MAX_ALLOWED >= __MAC_14_0
        if (@available(macOS 14.0, *)) {
            [types addObject:AVCaptureDeviceTypeMicrophone];
            [types addObject:AVCaptureDeviceTypeExternal];
        } else {
            [types addObject:AVCaptureDeviceTypeBuiltInMicrophone];
            [types addObject:AVCaptureDeviceTypeExternalUnknown];
        }
#else
        [types addObject:AVCaptureDeviceTypeBuiltInMicrophone];
        [types addObject:AVCaptureDeviceTypeExternalUnknown];
#endif
#pragma clang diagnostic pop
        AVCaptureDeviceDiscoverySession *session =
            [AVCaptureDeviceDiscoverySession discoverySessionWithDeviceTypes:types
                                                                   mediaType:AVMediaTypeAudio
                                                                    position:AVCaptureDevicePositionUnspecified];
        NSMutableString *out = [NSMutableString string];
        for (AVCaptureDevice *dev in session.devices) {
            NSString *uid = dev.uniqueID ?: @"";
            NSString *name = dev.localizedName ?: uid;
            uid = [uid stringByReplacingOccurrencesOfString:@"\t" withString:@" "];
            uid = [uid stringByReplacingOccurrencesOfString:@"\n" withString:@" "];
            name = [name stringByReplacingOccurrencesOfString:@"\t" withString:@" "];
            name = [name stringByReplacingOccurrencesOfString:@"\n" withString:@" "];
            [out appendFormat:@"%@\t%@\n", uid, name];
        }
        const char *utf8 = [out UTF8String];
        if (!utf8) {
            return strdup("");
        }
        return strdup(utf8);
    }
}

static void set_err(char **err_out, const char *msg) {
    if (err_out && msg) {
        *err_out = strdup(msg);
    }
}

AlcoveAudioCapture *alcove_mic_start(const char *device_uid, uintptr_t handle_id, char **err_out) {
    @autoreleasepool {
        AlcoveAudioCapture *cap = (AlcoveAudioCapture *)calloc(1, sizeof(AlcoveAudioCapture));
        if (!cap) {
            set_err(err_out, "内存分配失败");
            return NULL;
        }
        cap->handle_id = handle_id;
        cap->running = 1;

        AudioStreamBasicDescription fmt;
        memset(&fmt, 0, sizeof(fmt));
        fmt.mSampleRate = 16000.0;
        fmt.mFormatID = kAudioFormatLinearPCM;
        fmt.mFormatFlags = kLinearPCMFormatFlagIsSignedInteger | kLinearPCMFormatFlagIsPacked;
        fmt.mBytesPerPacket = 2;
        fmt.mFramesPerPacket = 1;
        fmt.mBytesPerFrame = 2;
        fmt.mChannelsPerFrame = 1;
        fmt.mBitsPerChannel = 16;

        OSStatus st = AudioQueueNewInput(&fmt, alcove_audio_input_cb, cap, NULL, kCFRunLoopCommonModes, 0, &cap->queue);
        if (st != noErr) {
            free(cap);
            set_err(err_out, "无法初始化 macOS 录音队列");
            return NULL;
        }

        if (device_uid && device_uid[0] != '\0') {
            CFStringRef uid = CFStringCreateWithCString(kCFAllocatorDefault, device_uid, kCFStringEncodingUTF8);
            if (uid) {
                // Best effort: fall back to system default if unplugged.
                AudioQueueSetProperty(cap->queue, kAudioQueueProperty_CurrentDevice, &uid, sizeof(uid));
                CFRelease(uid);
            }
        }

        UInt32 bufSize = ALCOVE_FRAMES_PER_BUFFER * fmt.mBytesPerFrame;
        for (int i = 0; i < ALCOVE_NUM_BUFFERS; i++) {
            st = AudioQueueAllocateBuffer(cap->queue, bufSize, &cap->buffers[i]);
            if (st != noErr) {
                AudioQueueDispose(cap->queue, true);
                free(cap);
                set_err(err_out, "无法分配录音缓冲区");
                return NULL;
            }
            st = AudioQueueEnqueueBuffer(cap->queue, cap->buffers[i], 0, NULL);
            if (st != noErr) {
                AudioQueueDispose(cap->queue, true);
                free(cap);
                set_err(err_out, "无法排队录音缓冲区");
                return NULL;
            }
        }

        st = AudioQueueStart(cap->queue, NULL);
        if (st != noErr) {
            AudioQueueDispose(cap->queue, true);
            free(cap);
            set_err(err_out, "无法启动麦克风录音，请检查系统设置中的麦克风权限");
            return NULL;
        }
        return cap;
    }
}

void alcove_mic_stop(AlcoveAudioCapture *cap, int immediate) {
    if (!cap) {
        return;
    }
    cap->running = 0;
    if (cap->queue) {
        AudioQueueStop(cap->queue, immediate ? true : false);
        AudioQueueDispose(cap->queue, true);
        cap->queue = NULL;
    }
    free(cap);
}
