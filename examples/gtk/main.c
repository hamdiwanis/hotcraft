#include <gtk/gtk.h>

typedef struct {
	GtkWidget *area, *label;
	int clicks;
} App;

static void draw(GtkDrawingArea *area, cairo_t *cr, int width, int height, gpointer data) {
	cairo_set_source_rgb(cr, 0.125, 0.1875, 0.25);
	cairo_paint(cr);
}

static void click(GtkButton *button, App *app) {
	app->clicks++;
	char *text = g_strdup_printf("%d clicks", app->clicks);
	gtk_label_set_text(GTK_LABEL(app->label), text);
	g_free(text);
}

static gboolean tick(GtkWidget *widget, GdkFrameClock *clock, gpointer data) {
	App *app = data;
	gtk_widget_queue_draw(app->area);
	return G_SOURCE_CONTINUE;
}

static void activate(GtkApplication *gtk, App *app) {
	GtkWidget *window = gtk_application_window_new(gtk);
	GtkWidget *box = gtk_box_new(GTK_ORIENTATION_VERTICAL, 0);
	GtkWidget *button = gtk_button_new_with_label("Click me");
	app->label = gtk_label_new("0 clicks");
	app->area = gtk_drawing_area_new();
	gtk_widget_set_vexpand(app->area, TRUE);
	gtk_drawing_area_set_draw_func(GTK_DRAWING_AREA(app->area), draw, app, NULL);
	g_signal_connect(button, "clicked", G_CALLBACK(click), app);
	gtk_widget_add_tick_callback(window, tick, app, NULL);
	gtk_box_append(GTK_BOX(box), button);
	gtk_box_append(GTK_BOX(box), app->label);
	gtk_box_append(GTK_BOX(box), app->area);
	gtk_window_set_child(GTK_WINDOW(window), box);
	gtk_window_set_default_size(GTK_WINDOW(window), 640, 360);
	gtk_window_present(GTK_WINDOW(window));
}

int main(int argc, char **argv) {
	App app = {0};
	GtkApplication *gtk = gtk_application_new(NULL, G_APPLICATION_NON_UNIQUE);
	g_signal_connect(gtk, "activate", G_CALLBACK(activate), &app);
	return g_application_run(G_APPLICATION(gtk), argc, argv);
}
