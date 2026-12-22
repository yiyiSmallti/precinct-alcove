package main

/*
#include <jni.h>
static inline jfloatArray floatsToJava(JNIEnv *env, void *p, int n) {
 jfloatArray a = (*env)->NewFloatArray(env,n);
 if(a) (*env)->SetFloatArrayRegion(env,a,0,n,(jfloat*)p);
 return a;
}
*/
import "C"
import (
	"time"
	"unsafe"

	"github.com/yiyiSmallti/precinct-alcove/internal/orb"
)

// orbEpoch is the clock every orb reads, so two on screen keep in step.
var orbEpoch = time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)

// The frame of the thinking orb in the state now, or the one still frame,
// for Orb.java to paint: the number of lines, then x1 y1 x2 y2 width grey
// alpha of each, then x y radius grey alpha of each dot. Lengths are in the
// orb's own 20-unit square, grey is 0 to 255 and alpha 0 to 1.
//
//export Java_cloud_precinct_alcovego_Orb_frame
func Java_cloud_precinct_alcovego_Orb_frame(env *C.JNIEnv, cls C.jclass, state C.jint, still, dark C.jboolean) C.jfloatArray {
	s := orb.State(state)
	t := orb.ReducedMotionT
	if still == 0 {
		t = time.Since(orbEpoch).Seconds()
	}
	var f orb.Frame
	orb.FrameAt(s, orb.Px20, t*orb.Speed(s, orb.Px20), &f)
	out := make([]float32, 1, 1+7*len(f.Lines)+5*len(f.Dots))
	out[0] = float32(len(f.Lines))
	ink := func(white, a float64) {
		g, alpha := orb.Ink(white, a, dark != 0)
		out = append(out, float32(g), float32(min(max(alpha, 0), 1)))
	}
	for _, l := range f.Lines {
		out = append(out, float32(l.X1), float32(l.Y1), float32(l.X2), float32(l.Y2), float32(l.W))
		ink(l.White, l.A)
	}
	for _, d := range f.Dots {
		out = append(out, float32(d.X), float32(d.Y), float32(d.R))
		ink(d.White, d.A)
	}
	return C.floatsToJava(env, unsafe.Pointer(&out[0]), C.int(len(out)))
}
