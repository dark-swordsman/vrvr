/* Decode a video through Media Foundation's source reader and report how it goes.
 *
 *   mfdecode.exe URL [FRAMES] [NV12|RGB32|I420]
 *
 * Proton's launcher drops stdout: set MFDECODE_OUT to a (Windows) file path to get the report.
 * Run under Proton (scripts/vrvr-check.py --mf ...) to exercise Wine's winegstreamer the way
 * VRChat's AVPro does: source resolver -> media source -> decoder MFT -> output type. Prints
 * the native and chosen output types, then one line per 60 frames, then
 * "result ok frames=N fps=X" or "result error <step> hr=0x...".
 *
 * Build: winegcc -b x86_64-windows -o mfdecode.exe mfdecode.c -lmfplat -lmfreadwrite -lmfuuid -lole32
 */
#define COBJMACROS
#include <stdio.h>
#include <windows.h>
#include <mfapi.h>
#include <mfidl.h>
#include <mfreadwrite.h>
#include <mferror.h>

static const char *subtype_name(const GUID *g)
{
    if (IsEqualGUID(g, &MFVideoFormat_H264)) return "H264";
    if (IsEqualGUID(g, &MFVideoFormat_NV12)) return "NV12";
    if (IsEqualGUID(g, &MFVideoFormat_I420)) return "I420";
    if (IsEqualGUID(g, &MFVideoFormat_IYUV)) return "IYUV";
    if (IsEqualGUID(g, &MFVideoFormat_RGB32)) return "RGB32";
    if (IsEqualGUID(g, &MFVideoFormat_ARGB32)) return "ARGB32";
    if (IsEqualGUID(g, &MFVideoFormat_YUY2)) return "YUY2";
    if (IsEqualGUID(g, &MFVideoFormat_VP90)) return "VP90";
    if (IsEqualGUID(g, &MFVideoFormat_AV1)) return "AV1";
    static char buf[16];
    snprintf(buf, sizeof(buf), "%08lx", g->Data1);
    return buf;
}

static void print_type(const char *what, IMFMediaType *t)
{
    GUID sub;
    UINT64 size = 0;
    IMFMediaType_GetGUID(t, &MF_MT_SUBTYPE, &sub);
    IMFMediaType_GetUINT64(t, &MF_MT_FRAME_SIZE, &size);
    printf("%s %s %ux%u\n", what, subtype_name(&sub), (unsigned)(size >> 32), (unsigned)size);
}

#define CHECK(step, x) do { hr = (x); if (FAILED(hr)) { printf("result error %s hr=0x%08lx\n", step, hr); fflush(stdout); return 1; } } while (0)

int main(int argc, char **argv)
{
    IMFSourceReader *reader;
    IMFAttributes *attrs;
    IMFMediaType *type;
    WCHAR url[2048];
    int frames = argc > 2 ? atoi(argv[2]) : 300, n = 0;
    const char *want = argc > 3 ? argv[3] : "NV12";
    const GUID *sub = !strcmp(want, "RGB32") ? &MFVideoFormat_RGB32 : !strcmp(want, "I420") ? &MFVideoFormat_I420 : &MFVideoFormat_NV12;
    LARGE_INTEGER f, t0, t1;
    HRESULT hr;

    if (getenv("MFDECODE_OUT")) freopen(getenv("MFDECODE_OUT"), "w", stdout);
    if (argc < 2) { printf("usage: mfdecode URL [FRAMES] [NV12|RGB32|I420]\n"); return 2; }
    MultiByteToWideChar(CP_UTF8, 0, argv[1], -1, url, (int)(sizeof(url) / sizeof(url[0])));
    CoInitializeEx(NULL, COINIT_MULTITHREADED);
    CHECK("MFStartup", MFStartup(MF_VERSION, 0));
    CHECK("attrs", MFCreateAttributes(&attrs, 1));
    IMFAttributes_SetUINT32(attrs, &MF_SOURCE_READER_ENABLE_ADVANCED_VIDEO_PROCESSING, TRUE);
    QueryPerformanceFrequency(&f);
    QueryPerformanceCounter(&t0);
    CHECK("open", MFCreateSourceReaderFromURL(url, attrs, &reader));
    IMFSourceReader_SetStreamSelection(reader, MF_SOURCE_READER_ALL_STREAMS, FALSE);
    IMFSourceReader_SetStreamSelection(reader, MF_SOURCE_READER_FIRST_VIDEO_STREAM, TRUE);
    CHECK("native type", IMFSourceReader_GetNativeMediaType(reader, MF_SOURCE_READER_FIRST_VIDEO_STREAM, 0, &type));
    print_type("native", type);
    IMFMediaType_Release(type);
    CHECK("create type", MFCreateMediaType(&type));
    IMFMediaType_SetGUID(type, &MF_MT_MAJOR_TYPE, &MFMediaType_Video);
    IMFMediaType_SetGUID(type, &MF_MT_SUBTYPE, sub);
    CHECK("set output type", IMFSourceReader_SetCurrentMediaType(reader, MF_SOURCE_READER_FIRST_VIDEO_STREAM, NULL, type));
    IMFMediaType_Release(type);
    CHECK("current type", IMFSourceReader_GetCurrentMediaType(reader, MF_SOURCE_READER_FIRST_VIDEO_STREAM, &type));
    print_type("output", type);
    IMFMediaType_Release(type);
    fflush(stdout);
    while (n < frames)
    {
        IMFSample *sample = NULL;
        DWORD flags = 0;
        LONGLONG ts;
        CHECK("read", IMFSourceReader_ReadSample(reader, MF_SOURCE_READER_FIRST_VIDEO_STREAM, 0, NULL, &flags, &ts, &sample));
        if (flags & MF_SOURCE_READERF_ENDOFSTREAM) { printf("eos\n"); break; }
        if (flags & MF_SOURCE_READERF_ERROR) { printf("result error stream-flag\n"); return 1; }
        if (!sample) continue;
        IMFSample_Release(sample);
        if (++n % 60 == 0) { printf("frame %d ts %.2f\n", n, ts / 1e7); fflush(stdout); }
    }
    QueryPerformanceCounter(&t1);
    printf("result ok frames=%d fps=%.1f\n", n, n / ((double)(t1.QuadPart - t0.QuadPart) / f.QuadPart));
    IMFSourceReader_Release(reader);
    MFShutdown();
    return 0;
}
