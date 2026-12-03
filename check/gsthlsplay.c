/* Play a URL in real time through playbin and report how it goes.
 *
 *   gsthlsplay URI SECONDS [SEEK_AT SEEK_TO]
 *
 * Video and audio go to fakesinks with sync=true, so media is consumed at playback speed
 * the way AVPro does it. Prints the position once a second ("pos 12.3"), "seek" when it
 * seeks (at SEEK_AT seconds of wall time, to SEEK_TO seconds), "buffering N%", and a final
 * line: "result ok played=X stalls=N max_stall=Y" or "result error ...". A stall is a
 * second in which the position did not move while PLAYING. Exit 0 when it played the
 * whole time without errors.
 *
 * Run with Proton's GStreamer inside the Steam runtime (scripts/vrvr-check.py --sabr).
 */
#include <gst/gst.h>
#include <stdio.h>
#include <stdlib.h>

int main(int argc, char **argv) {
    gst_init(&argc, &argv);
    if (argc < 3) {
        g_printerr("usage: gsthlsplay URI SECONDS [SEEK_AT SEEK_TO]\n");
        return 2;
    }
    double seconds = atof(argv[2]);
    double seek_at = argc > 4 ? atof(argv[3]) : -1, seek_to = argc > 4 ? atof(argv[4]) : 0;
    GstElement *p = gst_element_factory_make("playbin", NULL);
    GstElement *vs = gst_element_factory_make("fakesink", NULL), *as = gst_element_factory_make("fakesink", NULL);
    g_object_set(vs, "sync", TRUE, NULL);
    g_object_set(as, "sync", TRUE, NULL);
    g_object_set(p, "uri", argv[1], "video-sink", vs, "audio-sink", as, NULL);
    gst_element_set_state(p, GST_STATE_PLAYING);
    GstBus *bus = gst_element_get_bus(p);
    gint64 t0 = g_get_monotonic_time(), last_pos = -1;
    int stalls = 0, max_stall = 0, run = 0, seeked = 0, buffering = 0, rc = 0;
    double played = 0;
    while ((g_get_monotonic_time() - t0) / 1e6 < seconds) {
        GstMessage *m = gst_bus_timed_pop_filtered(bus, GST_SECOND / 4,
                                                   GST_MESSAGE_ERROR | GST_MESSAGE_EOS | GST_MESSAGE_BUFFERING);
        if (m) {
            if (GST_MESSAGE_TYPE(m) == GST_MESSAGE_ERROR) {
                GError *er; gchar *d;
                gst_message_parse_error(m, &er, &d);
                printf("result error %s | %s\n", er->message, d ? d : "");
                return 1;
            }
            if (GST_MESSAGE_TYPE(m) == GST_MESSAGE_EOS) {
                printf("eos\n");
                break;
            }
            if (GST_MESSAGE_TYPE(m) == GST_MESSAGE_BUFFERING) {
                int pct;
                gst_message_parse_buffering(m, &pct);
                if (pct < 100 && !buffering) printf("buffering %d%%\n", pct);
                buffering = pct < 100;
            }
            gst_message_unref(m);
        }
        double wall = (g_get_monotonic_time() - t0) / 1e6;
        if (seek_at >= 0 && !seeked && wall >= seek_at) {
            printf("seek to %.1f\n", seek_to);
            gst_element_seek_simple(p, GST_FORMAT_TIME, GST_SEEK_FLAG_FLUSH | GST_SEEK_FLAG_KEY_UNIT,
                                    (gint64)(seek_to * GST_SECOND));
            seeked = 1;
            last_pos = -1;
            run = 0;
        }
        static double next_tick = 1;
        if (wall >= next_tick) {
            next_tick += 1;
            gint64 pos = -1;
            gst_element_query_position(p, GST_FORMAT_TIME, &pos);
            printf("pos %.1f\n", pos / 1e9);
            fflush(stdout);
            if (last_pos >= 0 && pos >= 0) {
                if (pos - last_pos < GST_SECOND / 4) {
                    run++;
                    if (run > max_stall) max_stall = run;
                    if (run == 1) stalls++;
                } else {
                    played += (pos - last_pos) / 1e9;
                    run = 0;
                }
            }
            last_pos = pos;
        }
    }
    gint64 dur = -1;
    gst_element_query_duration(p, GST_FORMAT_TIME, &dur);
    printf("result %s played=%.1f stalls=%d max_stall=%d duration=%.1f\n",
           stalls ? "stalled" : "ok", played, stalls, max_stall, dur / 1e9);
    rc = stalls ? 1 : 0;
    gst_element_set_state(p, GST_STATE_NULL);
    return rc;
}
