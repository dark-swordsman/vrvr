#include <gst/gst.h>
int main(int argc,char**argv){gst_init(&argc,&argv);
 GError*e=NULL; GstElement*p=gst_parse_launch(argv[1],&e); if(!p){g_printerr("parse: %s\n",e->message);return 2;}
 gst_element_set_state(p,GST_STATE_PLAYING); GstBus*b=gst_element_get_bus(p);
 GstMessage*m=gst_bus_timed_pop_filtered(b,30*GST_SECOND,GST_MESSAGE_ERROR|GST_MESSAGE_EOS);
 int rc=1; if(m&&GST_MESSAGE_TYPE(m)==GST_MESSAGE_EOS){g_print("EOS ok\n");rc=0;} else if(m){GError*er;gchar*d;gst_message_parse_error(m,&er,&d);g_printerr("ERR: %s\n%s\n",er->message,d);} else g_printerr("timeout\n");
 gst_element_set_state(p,GST_STATE_NULL); return rc;}
