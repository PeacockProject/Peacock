// Headless display for exercising desktop setup. Never run a guest installer.
#include "oobe_wizard.c"

static void flush(lv_display_t *d, const lv_area_t *a, uint8_t *pixels) {
    lv_display_flush_ready(d);
}

int main(int argc, char **argv) {
    if(argc == 5 && !strcmp(argv[1], "--fetch-verify")) {
        char err[512];
        if(!getenv("https_proxy")) return 1;
        // Exhaust the automatic catalog retries once, so the desktop has
        // to request a manual retry even though configure.toml is loaded.
        if(strstr(argv[2], "desktops.toml") && access("catalog-tried", F_OK)) {
            fclose(fopen("catalog-tried", "w"));
            return 1;
        }
        int rc = bp_fetch_verify(argv[2], argv[3], argv[4], err, sizeof err);
        if(rc) fprintf(stderr, "%s\n", err);
        return rc;
    }
    if(argc != 1) return 2;
    lv_init();
    lv_display_t *d = lv_display_create(540, 960);
    static uint8_t buf[540*96*4];
    lv_display_set_buffers(d, buf, NULL, sizeof buf, LV_DISPLAY_RENDER_MODE_PARTIAL);
    lv_display_set_flush_cb(d, flush);
    oobe_cfg_t cfg = {
        .screen_w = 540, .screen_h = 960, .scale_pct = 100,
        .flavor = "alpine", .flavor_name = "Alpine",
        .blueprint_local = getenv("SIM_BLUEPRINT"), .answers_file = "answers.toml",
        .blueprint_base_url = "https://genmirror.peacockos.org/blueprints/edge/alpine",
        .blueprint_pubkey = "genmirror.pub",
    };
    prp_oobe_show(&cfg);
    int printed = 0;
    for(;;) {
        lv_tick_inc(10);
        lv_timer_handler();
        usleep(10000);
        if(!printed && W.code[0]) {
            puts(W.code);
            fflush(stdout);
            printed = 1;
        }
    }
}
