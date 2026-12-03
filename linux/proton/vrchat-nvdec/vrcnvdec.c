/* vrcnvdec: NVDEC decoders that always output system memory, for Wine's winegstreamer.
 *
 * Why: winegstreamer (Proton 11) links decodebin's raw video pad to videoconvert ! videoflip.
 * nvh264dec/nvvp9dec renegotiate on the first frame; GStreamer 1.28's videoconvert passes the
 * CUDAMemory caps feature through, so the decoder switches to CUDA memory, videoflip refuses
 * it, and the media source fails to open (AVPro: "codec not supported").
 *
 * What: for each NVDEC video decoder found, registers "vrc<name>" (e.g. vrcnvh264dec), a bin of
 *   <name> ! capsfilter caps=video/x-raw
 * with the decoder's sink caps, at rank PRIMARY+10, and drops the bare decoder to rank NONE so
 * nothing picks it directly. nvcodec itself is NOT on GST_PLUGIN_PATH: this plugin loads it
 * from ../lib/libgstnvcodec.so (relative to its own folder), or $VRC_NVDEC_NVCODEC.
 *
 * Queues: inside a decodebin (winegstreamer's URL path) the wrapper raises the decodebin's
 * multiqueue byte limit from 2 MB to QUEUE_BYTES (the 5 s time limit stays). 2 MB is only ~0.3 s
 * of 4K60 VP9; Media Engine wants audio further ahead than that, so the video queue filled, the
 * demuxer blocked and the audio queue ran dry: playback froze after ~13 s. CPU decoders hide
 * this by holding several frames themselves (frame threads); NVDEC passes frames straight on.
 *
 * Status log: one line per start or failure in ~/.cache/vrcnvdec.log (kept under 256 KB), so
 * a silent fallback to the CPU decoders shows up (scripts/vrvr-check.py reads it).
 *
 * Fallback: when nvcodec can't load or finds no CUDA device, nothing is registered and the CPU
 * decoders are used as before. If an NVDEC decoder fails to open, decodebin moves on to the next
 * decoder (winegstreamer's file path, wg_transform, does not; there the video fails to open).
 *
 * videoconvert: the plugin also registers its own "videoconvert" (optional OpenGL colour
 * conversion for Proton's video processor; see the section further down).
 *
 * Build: gcc -shared -fPIC -O2 -o libgstvrcnvdec.so vrcnvdec.c $(pkg-config --cflags --libs gstreamer-1.0)
 */
#include <gst/gst.h>
#include <string.h>
#include <stdio.h>
#include <unistd.h>
#include <glib/gstdio.h>

#define PACKAGE "vrcnvdec"
#define WRAP_RANK (GST_RANK_PRIMARY + 10)
#define QUEUE_BYTES (64 * 1024 * 1024)

GST_DEBUG_CATEGORY_STATIC(vrcnvdec_debug);
#define GST_CAT_DEFAULT vrcnvdec_debug

static const char *const inner_names[] = { "nvh264dec", "nvh265dec", "nvvp9dec", "nvav1dec", "nvvp8dec" };

/* nvcodec's decoder factories, kept from plugin_init. When GStreamer rebuilds its registry
 * inside VRChat (the first start after this plugin or the driver changes; Proton has no
 * gst-plugin-scanner), nvcodec isn't in a scanned folder, so the scan drops it and its features
 * as stale at the end. Creating "nvvp9dec" by name then failed for the rest of that process
 * and the CPU decoder took over. A kept factory still creates its element. */
static GstElementFactory *inner_factory[G_N_ELEMENTS(inner_names)];

static GstElement *make_inner(const char *name)
{
    for (guint i = 0; i < G_N_ELEMENTS(inner_names); i++)
        if (!strcmp(inner_names[i], name) && inner_factory[i])
            return gst_element_factory_create(inner_factory[i], "dec");
    return gst_element_factory_make(name, "dec");
}

typedef struct { GstBin parent; } VrcNvDec;
typedef struct { GstBinClass parent; const char *inner; } VrcNvDecClass;

static GstElementClass *bin_class;
static gboolean gl_on;   /* GPU colour conversion switch, read in plugin_init (see videoconvert below) */
static void claim_videoconvert(void);

static void status(GstElement *self, const char *fmt, ...)
{
    gchar *path = g_build_filename(g_get_user_cache_dir(), "vrcnvdec.log", NULL), *msg, *ts;
    GDateTime *now = g_date_time_new_now_local();
    GStatBuf st;
    va_list ap;
    FILE *f;

    if (g_stat(path, &st) == 0 && st.st_size > 256 * 1024)
        g_unlink(path);
    va_start(ap, fmt);
    msg = g_strdup_vprintf(fmt, ap);
    va_end(ap);
    ts = g_date_time_format(now, "%F %T");
    if ((f = fopen(path, "a")))
    {
        fprintf(f, "%s pid %d %s: %s\n", ts, (int)getpid(), self ? GST_OBJECT_NAME(self) : "plugin", msg);
        fclose(f);
    }
    GST_INFO_OBJECT(self, "%s", msg);
    g_free(ts);
    g_free(msg);
    g_date_time_unref(now);
    g_free(path);
}

static void raise_limit(GstElement *self, GObject *obj, const char *what)
{
    guint cur = 0;
    if (!g_object_class_find_property(G_OBJECT_GET_CLASS(obj), "max-size-bytes"))
        return;
    g_object_get(obj, "max-size-bytes", &cur, NULL);
    if (cur >= QUEUE_BYTES)
        return;
    g_object_set(obj, "max-size-bytes", (guint)QUEUE_BYTES, NULL);
    GST_INFO_OBJECT(self, "%s %s max-size-bytes %u -> %u", what, GST_OBJECT_NAME(obj), cur, QUEUE_BYTES);
}

/* Raise the byte limit of the decodebin we sit in (applied when it exposes its pads) and of
 * the multiqueue feeding us (applied now). */
static void raise_queue_limits(GstElement *self)
{
    GstPad *sink = gst_element_get_static_pad(self, "sink"), *peer;
    GstObject *o;

    for (o = GST_OBJECT_PARENT(self); o; o = GST_OBJECT_PARENT(o))
        if (!strcmp(G_OBJECT_TYPE_NAME(o), "GstDecodeBin"))
        {
            raise_limit(self, G_OBJECT(o), "decodebin");
            break;
        }
    if (sink && (peer = gst_pad_get_peer(sink)))
    {
        GstElement *up = gst_pad_get_parent_element(peer);
        if (up)
        {
            if (!strcmp(G_OBJECT_TYPE_NAME(up), "GstMultiQueue"))
                raise_limit(self, G_OBJECT(up), "multiqueue");
            gst_object_unref(up);
        }
        gst_object_unref(peer);
    }
    if (sink) gst_object_unref(sink);
}

static GstStateChangeReturn vrc_change_state(GstElement *self, GstStateChange t)
{
    GstStateChangeReturn ret;
    if (t == GST_STATE_CHANGE_NULL_TO_READY || t == GST_STATE_CHANGE_READY_TO_PAUSED)
        raise_queue_limits(self);
    ret = bin_class->change_state(self, t);
    if (ret == GST_STATE_CHANGE_FAILURE)
        status(self, "FAILED %s -> %s (CPU decoder takes over)",
               gst_element_state_get_name(GST_STATE_TRANSITION_CURRENT(t)),
               gst_element_state_get_name(GST_STATE_TRANSITION_NEXT(t)));
    else if (t == GST_STATE_CHANGE_READY_TO_PAUSED)
        status(self, gl_on ? "started; GL colour conversion on" : "started");
    return ret;
}

/* System-memory structures of the inner decoder's src template. */
static GstCaps *sysmem_only(GstCaps *caps)
{
    GstCaps *out = gst_caps_new_empty();
    for (guint i = 0; i < gst_caps_get_size(caps); i++)
    {
        GstCapsFeatures *f = gst_caps_get_features(caps, i);
        if (!f || gst_caps_features_is_equal(f, GST_CAPS_FEATURES_MEMORY_SYSTEM_MEMORY))
            gst_caps_append_structure(out, gst_structure_copy(gst_caps_get_structure(caps, i)));
    }
    return out;
}

static void vrc_class_init(gpointer klass, gpointer data)
{
    GstElementClass *ec = GST_ELEMENT_CLASS(klass);
    VrcNvDecClass *k = klass;
    GstElementFactory *f;
    gchar *longname;

    k->inner = data;
    if (!bin_class)
        bin_class = g_type_class_peek(GST_TYPE_BIN);
    ec->change_state = vrc_change_state;
    if (!(f = gst_element_factory_find(k->inner)))
        return;
    for (const GList *l = gst_element_factory_get_static_pad_templates(f); l; l = l->next)
    {
        GstStaticPadTemplate *t = l->data;
        GstCaps *caps = gst_static_pad_template_get_caps(t);
        if (t->direction == GST_PAD_SINK)
            gst_element_class_add_pad_template(ec, gst_pad_template_new("sink", GST_PAD_SINK, GST_PAD_ALWAYS, caps));
        else
        {
            GstCaps *sys = sysmem_only(caps);
            gst_element_class_add_pad_template(ec, gst_pad_template_new("src", GST_PAD_SRC, GST_PAD_ALWAYS, sys));
            gst_caps_unref(sys);
        }
        gst_caps_unref(caps);
    }
    longname = g_strdup_printf("%s (system memory)",
                               gst_element_factory_get_metadata(f, GST_ELEMENT_METADATA_LONGNAME));
    gst_element_class_set_metadata(ec, longname,
                                   gst_element_factory_get_metadata(f, GST_ELEMENT_METADATA_KLASS),
                                   "NVDEC decoder limited to system-memory output, for winegstreamer",
                                   "vrvr");
    g_free(longname);
    gst_object_unref(f);
}

static void vrc_instance_init(GTypeInstance *inst, gpointer klass)
{
    VrcNvDecClass *k = klass;
    GstElement *self = GST_ELEMENT(inst), *dec, *cf;
    GstPad *target, *ghost;
    GstCaps *caps;

    if (gl_on)
        claim_videoconvert();
    dec = make_inner(k->inner);
    cf = gst_element_factory_make("capsfilter", "sysmem");
    if (!dec || !cf)
    {
        /* No children and no pads: decodebin can't link it and tries the next decoder. */
        status(self, "FAILED: could not create %s or capsfilter", k->inner);
        if (dec) gst_object_unref(dec);
        if (cf) gst_object_unref(cf);
        return;
    }
    caps = gst_caps_new_empty_simple("video/x-raw");
    g_object_set(cf, "caps", caps, NULL);
    gst_caps_unref(caps);
    gst_bin_add_many(GST_BIN(self), dec, cf, NULL);
    gst_element_link(dec, cf);

    target = gst_element_get_static_pad(dec, "sink");
    ghost = gst_ghost_pad_new_from_template("sink", target, gst_element_class_get_pad_template(GST_ELEMENT_CLASS(klass), "sink"));
    gst_element_add_pad(self, ghost);
    gst_object_unref(target);
    target = gst_element_get_static_pad(cf, "src");
    ghost = gst_ghost_pad_new_from_template("src", target, gst_element_class_get_pad_template(GST_ELEMENT_CLASS(klass), "src"));
    gst_element_add_pad(self, ghost);
    gst_object_unref(target);
}

static gboolean load_nvcodec(GstPlugin *self)
{
    const gchar *path = g_getenv("VRC_NVDEC_NVCODEC");
    gchar *own_dir, *parent, *def = NULL;
    GstPlugin *p;
    GError *err = NULL;

    if ((p = gst_registry_find_plugin(gst_registry_get(), "nvcodec")) && gst_plugin_is_loaded(p))
    {
        gst_object_unref(p);
        return TRUE;
    }
    if (p) gst_object_unref(p);
    if (!path)
    {
        if (!gst_plugin_get_filename(self))
            return FALSE;
        own_dir = g_path_get_dirname(gst_plugin_get_filename(self));
        parent = g_path_get_dirname(own_dir);
        path = def = g_build_filename(parent, "lib", "libgstnvcodec.so", NULL);
        g_free(own_dir);
        g_free(parent);
    }
    if (!(p = gst_plugin_load_file(path, &err)))
    {
        status(NULL, "FAILED: could not load nvcodec from %s: %s", path, err ? err->message : "?");
        g_clear_error(&err);
        g_free(def);
        return FALSE;
    }
    GST_INFO("loaded nvcodec from %s", path);
    gst_object_unref(p);
    g_free(def);
    return TRUE;
}


/* ---- videoconvert, optionally through OpenGL, for Proton's video processor.
 * Proton's Media Engine converts NV12 -> BGRA in its video processor (wg_transform), which
 * creates "videoconvert" by name and converts on the CPU with every core (~1.8 cores at 4K60).
 * This plugin registers its own "videoconvert", always: GStreamer's registry cache keeps one
 * plugin per element name, so registering it only while the switch is on would leave no
 * videoconvert at all after switching off. What the element holds depends on the switch
 * (gl_on, read once per process when the plugin loads):
 *   on:  glupload ! glcolorconvert ! gldownload ! BGRA ! videoconvert  (Proton ships the GL
 *        plugin; the real videoconvert passes BGRA through, and converts on the CPU for any
 *        other format, so linking never fails on a format gldownload can't make)
 *   off, or a GL element missing: the real videoconvert alone, as without this plugin. */
typedef struct { GstBin parent; } VrcVideoConvert;
typedef struct { GstBinClass parent; } VrcVideoConvertClass;
static gint gl_used;   /* logged once per process */
static GstPlugin *self_plugin;   /* to register videoconvert again, see real_videoconvert */
static GType vc_type;

static GstStaticPadTemplate vc_sink = GST_STATIC_PAD_TEMPLATE("sink", GST_PAD_SINK, GST_PAD_ALWAYS, GST_STATIC_CAPS("video/x-raw"));
static GstStaticPadTemplate vc_src = GST_STATIC_PAD_TEMPLATE("src", GST_PAD_SRC, GST_PAD_ALWAYS, GST_STATIC_CAPS("video/x-raw"));

/* GStreamer's own videoconvert, by type: by name we would find ourselves. Looked up when an
 * element is made, not in plugin_init, so no other plugin is loaded during a registry scan. */
static GType real_videoconvert(void)
{
    GType t = g_type_from_name("GstVideoConvert");
    if (!t)
    {
        GstPlugin *p = gst_registry_find_plugin(gst_registry_get(), "videoconvertscale"), *loaded;
        if (p)
        {
            if ((loaded = gst_plugin_load(p)))
                gst_object_unref(loaded);
            gst_object_unref(p);
        }
        t = g_type_from_name("GstVideoConvert");
    }
    return t;
}

/* Make "videoconvert" ours. Loading GStreamer's videoconvertscale plugin (for the real one, or
 * for another of its elements) registers its own "videoconvert" over ours, and a cached registry
 * may list theirs; either way Proton would then get the CPU one. Called when a decoder or a
 * converter is made, at runtime (not during a registry scan), with the switch on. */
static void claim_videoconvert(void)
{
    GstElementFactory *f;

    if (!self_plugin || !vc_type || !real_videoconvert())
        return;
    f = gst_element_factory_find("videoconvert");
    if (!f || gst_element_factory_get_element_type(f) != vc_type)
        gst_element_register(self_plugin, "videoconvert", GST_RANK_NONE, vc_type);
    if (f)
        gst_object_unref(f);
}

/* Whether OpenGL conversion actually runs here: the elements can exist while no GL display or
 * context can be made, and then the video would fail instead of falling back. One 64x64 NV12
 * frame through glupload ! glcolorconvert ! gldownload, once per process. */
static gboolean gl_works(void)
{
    static gsize once;
    static gboolean ok;

    if (g_once_init_enter(&once))
    {
        GError *err = NULL;
        GstElement *p = gst_parse_launch("appsrc name=src format=time caps=video/x-raw,format=NV12,width=64,height=64,framerate=30/1 "
                                         "! glupload ! glcolorconvert ! gldownload ! video/x-raw,format=BGRA ! appsink name=sink sync=false", &err);
        if (p)
        {
            GstElement *src = gst_bin_get_by_name(GST_BIN(p), "src"), *sink = gst_bin_get_by_name(GST_BIN(p), "sink");
            GstBuffer *buf = gst_buffer_new_allocate(NULL, 64 * 64 * 3 / 2, NULL);
            GstSample *sample = NULL;
            GstFlowReturn fr;

            gst_buffer_memset(buf, 0, 0x80, 64 * 64 * 3 / 2);
            GST_BUFFER_PTS(buf) = 0;
            GST_BUFFER_DURATION(buf) = GST_SECOND / 30;
            if (src && sink && gst_element_set_state(p, GST_STATE_PLAYING) != GST_STATE_CHANGE_FAILURE)
            {
                g_signal_emit_by_name(src, "push-buffer", buf, &fr);
                g_signal_emit_by_name(src, "end-of-stream", &fr);
                g_signal_emit_by_name(sink, "try-pull-sample", (GstClockTime)(3 * GST_SECOND), &sample);
            }
            ok = sample != NULL;
            if (sample) gst_sample_unref(sample);
            gst_buffer_unref(buf);
            gst_element_set_state(p, GST_STATE_NULL);
            if (src) gst_object_unref(src);
            if (sink) gst_object_unref(sink);
            gst_object_unref(p);
        }
        if (!ok)
            status(NULL, "GL colour conversion unavailable (OpenGL test failed%s%s); converting on the CPU",
                   err ? ": " : "", err ? err->message : "");
        g_clear_error(&err);
        g_once_init_leave(&once, 1);
    }
    return ok;
}

/* n-threads: passed on to the inner real videoconvert (Proton sets 0 = all cores). */
static void vc_set_property(GObject *o, guint id, const GValue *v, GParamSpec *ps)
{
    GstElement *inner = gst_bin_get_by_name(GST_BIN(o), "cpu");
    if (inner)
    {
        g_object_set_property(G_OBJECT(inner), "n-threads", v);
        gst_object_unref(inner);
    }
}

static void vc_get_property(GObject *o, guint id, GValue *v, GParamSpec *ps)
{
    GstElement *inner = gst_bin_get_by_name(GST_BIN(o), "cpu");
    if (inner)
    {
        g_object_get_property(G_OBJECT(inner), "n-threads", v);
        gst_object_unref(inner);
    }
    else
        g_value_set_uint(v, 1);
}

static void vc_class_init(gpointer klass, gpointer data)
{
    GObjectClass *oc = klass;
    GstElementClass *ec = klass;
    oc->set_property = vc_set_property;
    oc->get_property = vc_get_property;
    g_object_class_install_property(oc, 1, g_param_spec_uint("n-threads", "Threads", "Maximum number of threads to use",
                                                             0, G_MAXUINT, 1, G_PARAM_READWRITE));
    gst_element_class_add_static_pad_template(ec, &vc_sink);
    gst_element_class_add_static_pad_template(ec, &vc_src);
    gst_element_class_set_static_metadata(ec, "Colorspace converter (optionally OpenGL)", "Filter/Converter/Video",
                                          "videoconvert, or OpenGL colour conversion when the gl-convert switch is on (vrvr)",
                                          "vrvr");
}

static void ghost(GstElement *self, GstElement *el, const char *name)
{
    GstPad *t = gst_element_get_static_pad(el, name);
    gst_element_add_pad(self, gst_ghost_pad_new(name, t));
    gst_object_unref(t);
}

static void vc_instance_init(GTypeInstance *inst, gpointer klass)
{
    GstElement *self = GST_ELEMENT(inst), *cpu, *up = NULL, *cc = NULL, *down = NULL, *rgb = NULL;
    GType real = real_videoconvert();

    if (!real)
    {
        /* No pads: linking fails and Proton reports it, as with a missing plugin. */
        status(self, "FAILED: GStreamer's videoconvert not found");
        return;
    }
    cpu = g_object_new(real, "name", "cpu", NULL);
    if (gl_on)
        claim_videoconvert();
    if (gl_on && gl_works())
    {
        up = gst_element_factory_make("glupload", NULL);
        cc = gst_element_factory_make("glcolorconvert", NULL);
        down = gst_element_factory_make("gldownload", NULL);
        rgb = gst_element_factory_make("capsfilter", NULL);
    }
    if (up && cc && down && rgb)
    {
        GstCaps *caps = gst_caps_from_string("video/x-raw, format=(string)BGRA");
        g_object_set(rgb, "caps", caps, NULL);
        gst_caps_unref(caps);
        gst_bin_add_many(GST_BIN(self), up, cc, down, rgb, cpu, NULL);
        gst_element_link_many(up, cc, down, rgb, cpu, NULL);
        ghost(self, up, "sink");
        ghost(self, cpu, "src");
        if (!g_atomic_int_exchange(&gl_used, 1))
            status(self, "GL colour conversion in use");
        return;
    }
    if (gl_on && gl_works() && (!up || !cc || !down))
        status(self, "GL colour conversion unavailable (missing:%s%s%s); converting on the CPU",
               up ? "" : " glupload", cc ? "" : " glcolorconvert", down ? "" : " gldownload");
    if (up) gst_object_unref(up);
    if (cc) gst_object_unref(cc);
    if (down) gst_object_unref(down);
    if (rgb) gst_object_unref(rgb);
    gst_bin_add(GST_BIN(self), cpu);
    ghost(self, cpu, "sink");
    ghost(self, cpu, "src");
}

static void register_videoconvert(GstPlugin *plugin)
{
    GTypeInfo info = { sizeof(VrcVideoConvertClass), NULL, NULL, vc_class_init, NULL, NULL,
                       sizeof(VrcVideoConvert), 0, vc_instance_init, NULL };
    GType type = g_type_from_name("VrcVideoConvert");

    if (!type)
        type = g_type_register_static(GST_TYPE_BIN, "VrcVideoConvert", &info, 0);
    if (self_plugin != plugin)
    {
        if (self_plugin)
            gst_object_unref(self_plugin);
        self_plugin = gst_object_ref(plugin);
    }
    vc_type = type;
    gst_element_register(plugin, "videoconvert", GST_RANK_NONE, type);
    if (gl_on)
        status(NULL, "GL colour conversion on (gl-convert)");
}

/* The switch: the file "gl-convert" in the install folder (the app writes it), e.g.
 * ~/.local/share/vrchat-nvdec/gl-convert. VRC_GL_CONVERT=1/0 overrides it, for testing. */
static gboolean gl_convert_wanted(GstPlugin *plugin)
{
    const gchar *env = g_getenv("VRC_GL_CONVERT");
    gchar *own, *parent, *flag;
    gboolean on;

    if (env)
        return !strcmp(env, "1");
    if (!gst_plugin_get_filename(plugin))
        return FALSE;
    own = g_path_get_dirname(gst_plugin_get_filename(plugin));
    parent = g_path_get_dirname(own);
    flag = g_build_filename(parent, "gl-convert", NULL);
    on = g_file_test(flag, G_FILE_TEST_EXISTS);
    g_free(own);
    g_free(parent);
    g_free(flag);
    return on;
}

static gboolean plugin_init(GstPlugin *plugin)
{
    GST_DEBUG_CATEGORY_INIT(vrcnvdec_debug, "vrcnvdec", 0, "NVDEC system-memory wrappers");
    /* Rescan this plugin when the NVIDIA driver or the nvcodec copy changes. Without this a scan
     * that ran while CUDA was broken (driver updated, not yet rebooted) would be cached with no
     * decoders, and NVDEC would stay off until this file changed. In the Steam runtime the host's
     * driver libraries appear under /run/host/usr/lib, named libcuda.so.<driver version>. */
    {
        gchar *lib = NULL;
        if (gst_plugin_get_filename(plugin))
        {
            gchar *own = g_path_get_dirname(gst_plugin_get_filename(plugin)), *parent = g_path_get_dirname(own);
            lib = g_build_filename(parent, "lib", NULL);
            g_free(own);
            g_free(parent);
        }
        gst_plugin_add_dependency_simple(plugin, NULL, "/run/host/usr/lib:/usr/lib", "libcuda.so.,libnvcuvid.so.",
                                         GST_PLUGIN_DEPENDENCY_FLAG_FILE_NAME_IS_PREFIX);
        if (lib)
            gst_plugin_add_dependency_simple(plugin, NULL, lib, "libgstnvcodec.so", GST_PLUGIN_DEPENDENCY_FLAG_NONE);
        g_free(lib);
    }
    gl_on = gl_convert_wanted(plugin);
    register_videoconvert(plugin);
    if (!load_nvcodec(plugin))
        return TRUE;   /* registers nothing: CPU decoders stay in charge */
    for (guint i = 0; i < G_N_ELEMENTS(inner_names); i++)
    {
        GstElementFactory *f = gst_element_factory_find(inner_names[i]);
        gchar *name, *tname;
        GTypeInfo info = { sizeof(VrcNvDecClass), NULL, NULL, vrc_class_init, NULL, inner_names[i],
                           sizeof(VrcNvDec), 0, vrc_instance_init, NULL };
        GType type;

        if (!f)
            continue;
        gst_plugin_feature_set_rank(GST_PLUGIN_FEATURE(f), GST_RANK_NONE);
        if (inner_factory[i])
            gst_object_unref(inner_factory[i]);
        inner_factory[i] = f;   /* kept: see inner_factory */
        name = g_strdup_printf("vrc%s", inner_names[i]);
        tname = g_strdup_printf("VrcNvDec_%s", inner_names[i]);
        if (!(type = g_type_from_name(tname)))
            type = g_type_register_static(GST_TYPE_BIN, tname, &info, 0);
        if (gst_element_register(plugin, name, WRAP_RANK, type))
            GST_INFO("registered %s", name);
        g_free(name);
        g_free(tname);
    }
    return TRUE;
}

GST_PLUGIN_DEFINE(GST_VERSION_MAJOR, GST_VERSION_MINOR, vrcnvdec,
                  "NVDEC decoders limited to system memory, for winegstreamer",
                  plugin_init, "1.0", "LGPL", PACKAGE, "local")
