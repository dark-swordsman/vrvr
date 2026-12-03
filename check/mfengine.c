/* Play a URL through Media Foundation's Media Engine the way VRChat's AVPro does
 * ("MF-MediaEngine-Hardware"): D3D11 device + DXGI device manager, BGRA output, frame-server
 * mode with TransferVideoFrame into a texture at 60 Hz, audio on.
 *
 *   mfengine.exe URL SECONDS
 *
 * Prints once a second "t=<wall> pos=<media time> frames=<transferred>" and events
 * (play, waiting, stalled, error), then "result ok|stalled|error ...". A stall is a second in
 * which the media time did not move while playing.
 * Proton's launcher drops stdout: set MFENGINE_OUT to a (Windows) file path for the report.
 *
 * Build: winegcc -b x86_64-windows -o mfengine.exe mfengine.c -lmfplat -lmfuuid -ld3d11 -ldxgi -lole32 -luuid
 */
#define COBJMACROS
#include <stdio.h>
#include <windows.h>
#include <d3d11.h>
#include <mfapi.h>
#include <mfmediaengine.h>
#include <initguid.h>
DEFINE_GUID(IID_ID3D10Multithread_local, 0x9b7e4e00, 0x342c, 0x4106, 0xa1, 0x9f, 0x4f, 0x27, 0x04, 0xf6, 0x89, 0xf0);

static LONG frames_ready;
static volatile LONG last_event, error_code;

typedef struct { IMFMediaEngineNotify iface; } notify_t;

static HRESULT WINAPI n_qi(IMFMediaEngineNotify *i, REFIID riid, void **out)
{
    if (IsEqualIID(riid, &IID_IMFMediaEngineNotify) || IsEqualIID(riid, &IID_IUnknown)) { *out = i; return S_OK; }
    *out = NULL;
    return E_NOINTERFACE;
}
static ULONG WINAPI n_addref(IMFMediaEngineNotify *i) { return 2; }
static ULONG WINAPI n_release(IMFMediaEngineNotify *i) { return 1; }
static HRESULT WINAPI n_event(IMFMediaEngineNotify *i, DWORD ev, DWORD_PTR p1, DWORD p2)
{
    const char *name = NULL;
    switch (ev)
    {
        case MF_MEDIA_ENGINE_EVENT_LOADEDMETADATA: name = "loadedmetadata"; break;
        case MF_MEDIA_ENGINE_EVENT_CANPLAY: name = "canplay"; break;
        case MF_MEDIA_ENGINE_EVENT_PLAYING: name = "playing"; break;
        case MF_MEDIA_ENGINE_EVENT_WAITING: name = "waiting"; break;
        case MF_MEDIA_ENGINE_EVENT_STALLED: name = "stalled"; break;
        case MF_MEDIA_ENGINE_EVENT_ENDED: name = "ended"; break;
        case MF_MEDIA_ENGINE_EVENT_ERROR: name = "error"; error_code = p2 ? p2 : 1; break;
        case MF_MEDIA_ENGINE_EVENT_SEEKED: name = "seeked"; break;
        case MF_MEDIA_ENGINE_EVENT_BUFFERINGSTARTED: name = "bufferingstarted"; break;
        case MF_MEDIA_ENGINE_EVENT_BUFFERINGENDED: name = "bufferingended"; break;
        default: break;
    }
    if (name) { printf("event %s (%lx)\n", name, p2); fflush(stdout); }
    last_event = ev;
    return S_OK;
}
static const IMFMediaEngineNotifyVtbl n_vtbl = { n_qi, n_addref, n_release, n_event };

int main(int argc, char **argv)
{
    IMFMediaEngineClassFactory *factory;
    IMFDXGIDeviceManager *manager;
    IMFMediaEngine *engine;
    IMFAttributes *attrs;
    ID3D11Device *device;
    ID3D11Texture2D *tex = NULL;
    notify_t notify = { { &n_vtbl } };
    UINT token;
    WCHAR url[2048];
    BSTR burl;
    double seconds, last_pos = -1, played = 0;
    int frames = 0, stalls = 0, run = 0, max_stall = 0;
    DWORD start, next_tick = 1000;
    HRESULT hr;

    if (getenv("MFENGINE_OUT")) freopen(getenv("MFENGINE_OUT"), "w", stdout);
    if (argc < 3) { printf("usage: mfengine URL SECONDS\n"); return 2; }
    seconds = atof(argv[2]);
    MultiByteToWideChar(CP_UTF8, 0, argv[1], -1, url, (int)(sizeof(url) / sizeof(url[0])));
    CoInitializeEx(NULL, COINIT_MULTITHREADED);
    MFStartup(MF_VERSION, 0);
    if (FAILED(hr = D3D11CreateDevice(NULL, D3D_DRIVER_TYPE_HARDWARE, NULL, D3D11_CREATE_DEVICE_VIDEO_SUPPORT | D3D11_CREATE_DEVICE_BGRA_SUPPORT,
                                      NULL, 0, D3D11_SDK_VERSION, &device, NULL, NULL)))
    { printf("result error d3d11 hr=0x%08lx\n", hr); return 1; }
    {
        ID3D10Multithread *mt;
        if (SUCCEEDED(ID3D11Device_QueryInterface(device, &IID_ID3D10Multithread_local, (void **)&mt)))
        { ID3D10Multithread_SetMultithreadProtected(mt, TRUE); ID3D10Multithread_Release(mt); }
    }
    MFCreateDXGIDeviceManager(&token, &manager);
    IMFDXGIDeviceManager_ResetDevice(manager, (IUnknown *)device, token);
    MFCreateAttributes(&attrs, 3);
    IMFAttributes_SetUnknown(attrs, &MF_MEDIA_ENGINE_CALLBACK, (IUnknown *)&notify.iface);
    IMFAttributes_SetUnknown(attrs, &MF_MEDIA_ENGINE_DXGI_MANAGER, (IUnknown *)manager);
    IMFAttributes_SetUINT32(attrs, &MF_MEDIA_ENGINE_VIDEO_OUTPUT_FORMAT, DXGI_FORMAT_B8G8R8A8_UNORM);
    if (FAILED(hr = CoCreateInstance(&CLSID_MFMediaEngineClassFactory, NULL, CLSCTX_INPROC_SERVER,
                                     &IID_IMFMediaEngineClassFactory, (void **)&factory)))
    { printf("result error factory hr=0x%08lx\n", hr); return 1; }
    if (FAILED(hr = IMFMediaEngineClassFactory_CreateInstance(factory, 0, attrs, &engine)))
    { printf("result error engine hr=0x%08lx\n", hr); return 1; }
    burl = SysAllocString(url);
    IMFMediaEngine_SetSource(engine, burl);
    IMFMediaEngine_Play(engine);
    start = GetTickCount();
    while (GetTickCount() - start < seconds * 1000)
    {
        LONGLONG pts;
        Sleep(16);
        if (error_code) break;
        if (IMFMediaEngine_OnVideoStreamTick(engine, &pts) == S_OK)
        {
            if (!tex)
            {
                DWORD w = 0, h = 0;
                D3D11_TEXTURE2D_DESC d = { 0 };
                IMFMediaEngine_GetNativeVideoSize(engine, &w, &h);
                if (!w || !h) continue;
                d.Width = w; d.Height = h; d.MipLevels = 1; d.ArraySize = 1; d.Format = DXGI_FORMAT_B8G8R8A8_UNORM;
                d.SampleDesc.Count = 1; d.Usage = D3D11_USAGE_DEFAULT; d.BindFlags = D3D11_BIND_RENDER_TARGET | D3D11_BIND_SHADER_RESOURCE;
                ID3D11Device_CreateTexture2D(device, &d, NULL, &tex);
                printf("video %lux%lu\n", w, h);
            }
            {
                D3D11_TEXTURE2D_DESC d;
                RECT r;
                MFARGB black = { 0 };
                ID3D11Texture2D_GetDesc(tex, &d);
                SetRect(&r, 0, 0, d.Width, d.Height);
                if (SUCCEEDED(IMFMediaEngine_TransferVideoFrame(engine, (IUnknown *)tex, NULL, &r, &black))) frames++;
            }
        }
        if (GetTickCount() - start >= next_tick)
        {
            double pos = IMFMediaEngine_GetCurrentTime(engine);
            next_tick += 1000;
            printf("t=%lu pos=%.2f frames=%d\n", (GetTickCount() - start) / 1000, pos, frames);
            fflush(stdout);
            if (last_pos >= 0 && !IMFMediaEngine_IsPaused(engine))
            {
                if (pos - last_pos < 0.25) { run++; if (run > max_stall) max_stall = run; if (run == 1) stalls++; }
                else { played += pos - last_pos; run = 0; }
            }
            last_pos = pos;
        }
    }
    if (error_code) { printf("result error media-engine code=%ld frames=%d\n", error_code, frames); return 1; }
    printf("result %s played=%.1f stalls=%d max_stall=%d frames=%d\n", stalls ? "stalled" : "ok", played, stalls, max_stall, frames);
    fflush(stdout);
    IMFMediaEngine_Shutdown(engine);
    ExitProcess(stalls ? 1 : 0);
}
