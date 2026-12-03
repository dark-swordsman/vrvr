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

typedef struct { GstBin parent; } VrcNvDec;
typedef struct { GstBinClass parent; const char *inner; } VrcNvDecClass;

static GstElementClass *bin_class;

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
        status(self, "started");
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

    dec = gst_element_factory_make(k->inner, "dec");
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
        gst_object_unref(f);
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
