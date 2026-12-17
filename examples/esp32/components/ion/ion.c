#include "ion.h"

#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "esp_log.h"
#include "esp_timer.h"
#include "mqtt_client.h"

#define MAX_DEVICES 8
#define TOPIC_LEN 128

static const char *TAG = "ion";

typedef struct {
    char *local;
    char *name;
    char *caps_json;
} device_t;

struct ion {
    ion_config_t cfg;
    char root[48];   /* "<prefix>/v1" */
    esp_mqtt_client_handle_t client;
    device_t devices[MAX_DEVICES];
    int n_devices;
    unsigned long next_id;
    bool connected;
};

static const char *err_code(ion_err_t e)
{
    switch (e) {
    case ION_ERR_UNKNOWN_COMMAND: return "unknown_command";
    case ION_ERR_BAD_ARGS: return "bad_args";
    case ION_ERR_UNREACHABLE: return "unreachable";
    case ION_ERR_BUSY: return "busy";
    default: return "internal";
    }
}

/* Envelope common to every message. ts = 0: the core fills in the time. */
static cJSON *envelope(ion_handle_t h, const char *t)
{
    cJSON *m = cJSON_CreateObject();
    cJSON_AddNumberToObject(m, "v", 1);
    cJSON_AddStringToObject(m, "t", t);
    cJSON_AddNumberToObject(m, "id", (double)h->next_id++);
    cJSON_AddNumberToObject(m, "ts", 0);
    cJSON_AddStringToObject(m, "src", h->cfg.node_id);
    return m;
}

static bool publish(ion_handle_t h, const char *topic, cJSON *m, int qos, int retain)
{
    char *s = cJSON_PrintUnformatted(m);
    cJSON_Delete(m);
    if (!s) {
        return false;
    }
    int id = h->connected ? esp_mqtt_client_publish(h->client, topic, s, 0, qos, retain) : -1;
    free(s);
    return id >= 0;
}

static void dev_topic(ion_handle_t h, char *buf, const char *kind, const char *local, const char *suffix)
{
    snprintf(buf, TOPIC_LEN, "%s/%s/%s/%s%s", h->root, kind, h->cfg.node_id, local, suffix);
}

static device_t *find_device(ion_handle_t h, const char *local)
{
    for (int i = 0; i < h->n_devices; i++) {
        if (strcmp(h->devices[i].local, local) == 0) {
            return &h->devices[i];
        }
    }
    return NULL;
}

static void publish_meta(ion_handle_t h, device_t *d)
{
    char topic[TOPIC_LEN], dev[96];
    snprintf(dev, sizeof dev, "%s.%s", h->cfg.node_id, d->local);
    cJSON *m = envelope(h, "meta");
    cJSON_AddStringToObject(m, "dev", dev);
    if (d->name) {
        cJSON_AddStringToObject(m, "name", d->name);
    }
    cJSON *caps = cJSON_Parse(d->caps_json);
    cJSON_AddItemToObject(m, "caps", caps ? caps : cJSON_CreateObject());
    dev_topic(h, topic, "dev", d->local, "/meta");
    publish(h, topic, m, 1, 1);
}

static void publish_all(ion_handle_t h)
{
    char topic[TOPIC_LEN];
    cJSON *m = envelope(h, "manifest");
    cJSON_AddStringToObject(m, "kind", h->cfg.kind ? h->cfg.kind : "esp32");
    cJSON_AddStringToObject(m, "version", h->cfg.version ? h->cfg.version : "0");
    cJSON *proto = cJSON_AddArrayToObject(m, "proto");
    cJSON_AddItemToArray(proto, cJSON_CreateNumber(1));
    cJSON *host = cJSON_AddObjectToObject(m, "host");
    cJSON_AddStringToObject(host, "os", "esp-idf");
    cJSON_AddStringToObject(host, "arch", "xtensa");
    snprintf(topic, sizeof topic, "%s/node/%s/manifest", h->root, h->cfg.node_id);
    publish(h, topic, m, 1, 1);

    snprintf(topic, sizeof topic, "%s/node/%s/status", h->root, h->cfg.node_id);
    esp_mqtt_client_publish(h->client, topic, "online", 0, 1, 1);

    for (int i = 0; i < h->n_devices; i++) {
        publish_meta(h, &h->devices[i]);
    }
}

static void send_ack(ion_handle_t h, const cJSON *re, ion_err_t err, const char *status)
{
    char topic[TOPIC_LEN];
    cJSON *m = envelope(h, "ack");
    cJSON_AddItemToObject(m, "re", cJSON_Duplicate(re, 1));
    cJSON_AddStringToObject(m, "status", status ? status : (err == ION_OK ? "ok" : "error"));
    if (!status && err != ION_OK) {
        cJSON_AddStringToObject(m, "code", err_code(err));
    }
    snprintf(topic, sizeof topic, "%s/ack/%s", h->root, h->cfg.node_id);
    publish(h, topic, m, 1, 0);
}

static void handle_action(ion_handle_t h, const char *data, int len)
{
    cJSON *m = cJSON_ParseWithLength(data, len);
    if (!m) {
        ESP_LOGW(TAG, "bad action payload");
        return;
    }
    const cJSON *id = cJSON_GetObjectItem(m, "id");
    const cJSON *dev = cJSON_GetObjectItem(m, "dev");
    const cJSON *cmd = cJSON_GetObjectItem(m, "cmd");
    const cJSON *args = cJSON_GetObjectItem(m, "args");
    size_t nl = strlen(h->cfg.node_id);
    if (!id || !cJSON_IsString(dev) || !cJSON_IsString(cmd)) {
        cJSON_Delete(m);
        return;
    }
    const char *d = dev->valuestring;
    if (strncmp(d, h->cfg.node_id, nl) != 0 || d[nl] != '.' || !find_device(h, d + nl + 1)) {
        char topic[TOPIC_LEN];
        cJSON *a = envelope(h, "ack");
        cJSON_AddItemToObject(a, "re", cJSON_Duplicate(id, 1));
        cJSON_AddStringToObject(a, "status", "error");
        cJSON_AddStringToObject(a, "code", "unknown_device");
        snprintf(topic, sizeof topic, "%s/ack/%s", h->root, h->cfg.node_id);
        publish(h, topic, a, 1, 0);
        cJSON_Delete(m);
        return;
    }
    /* Actions are executed synchronously, in order, in the MQTT task:
     * keep the callback short (no long blocking). TTL is not checked here
     * because the ESP32 has no reliable clock; it acts immediately. */
    ion_err_t err = h->cfg.on_action
        ? h->cfg.on_action(d + nl + 1, cmd->valuestring, args, h->cfg.ctx)
        : ION_ERR_UNKNOWN_COMMAND;
    send_ack(h, id, err, NULL);
    cJSON_Delete(m);
}

static void handle_sys(ion_handle_t h, const char *data, int len)
{
    cJSON *m = cJSON_ParseWithLength(data, len);
    if (!m) {
        return;
    }
    const cJSON *t = cJSON_GetObjectItem(m, "t");
    const cJSON *src = cJSON_GetObjectItem(m, "src");
    if (cJSON_IsString(t) && cJSON_IsString(src) && strcmp(src->valuestring, "core") == 0 &&
        strcmp(t->valuestring, "sync") == 0) {
        publish_all(h);
    }
    cJSON_Delete(m);
}

static void on_mqtt_event(void *arg, esp_event_base_t base, int32_t event_id, void *event_data)
{
    ion_handle_t h = arg;
    esp_mqtt_event_handle_t ev = event_data;
    char topic[TOPIC_LEN];
    switch ((esp_mqtt_event_id_t)event_id) {
    case MQTT_EVENT_CONNECTED:
        ESP_LOGI(TAG, "connected");
        h->connected = true;
        snprintf(topic, sizeof topic, "%s/act/%s", h->root, h->cfg.node_id);
        esp_mqtt_client_subscribe(h->client, topic, 1);
        snprintf(topic, sizeof topic, "%s/sys/%s", h->root, h->cfg.node_id);
        esp_mqtt_client_subscribe(h->client, topic, 1);
        publish_all(h);
        break;
    case MQTT_EVENT_DISCONNECTED:
        ESP_LOGW(TAG, "disconnected");
        h->connected = false;
        break;
    case MQTT_EVENT_DATA: {
        /* Messages larger than the MQTT buffer arrive in chunks: ignore those. */
        if (ev->current_data_offset != 0 || ev->data_len != ev->total_data_len) {
            ESP_LOGW(TAG, "message too large, ignored");
            break;
        }
        int n = snprintf(topic, sizeof topic, "%.*s", ev->topic_len, ev->topic);
        if (n <= 0) {
            break;
        }
        const char *rest = topic + strlen(h->root);
        if (strncmp(rest, "/act/", 5) == 0) {
            handle_action(h, ev->data, ev->data_len);
        } else if (strncmp(rest, "/sys/", 5) == 0) {
            handle_sys(h, ev->data, ev->data_len);
        }
        break;
    }
    default:
        break;
    }
}

ion_handle_t ion_init(const ion_config_t *cfg)
{
    ion_handle_t h = calloc(1, sizeof(struct ion));
    if (!h) {
        return NULL;
    }
    h->cfg = *cfg;
    h->next_id = 1;
    snprintf(h->root, sizeof h->root, "%s/v1", cfg->prefix ? cfg->prefix : "ion");

    static char lwt_topic[TOPIC_LEN];
    static char client_id[64];
    snprintf(lwt_topic, sizeof lwt_topic, "%s/node/%s/status", h->root, cfg->node_id);
    snprintf(client_id, sizeof client_id, "ion-%s", cfg->node_id);

    esp_mqtt_client_config_t mc = {
        .broker.address.uri = cfg->broker_uri,
        .credentials.client_id = client_id,
        .credentials.username = cfg->node_id,
        .credentials.authentication.password = cfg->password,
        .session.keepalive = 60,
        .session.last_will = {
            .topic = lwt_topic,
            .msg = "offline",
            .qos = 1,
            .retain = 1,
        },
    };
    h->client = esp_mqtt_client_init(&mc);
    if (!h->client) {
        free(h);
        return NULL;
    }
    esp_mqtt_client_register_event(h->client, ESP_EVENT_ANY_ID, on_mqtt_event, h);
    return h;
}

bool ion_start(ion_handle_t h)
{
    return esp_mqtt_client_start(h->client) == ESP_OK;
}

bool ion_add_device(ion_handle_t h, const char *local, const char *name, const char *caps_json)
{
    if (h->n_devices >= MAX_DEVICES || strpbrk(local, "./+#")) {
        return false;
    }
    device_t *d = &h->devices[h->n_devices++];
    d->local = strdup(local);
    d->name = name ? strdup(name) : NULL;
    d->caps_json = strdup(caps_json ? caps_json : "{}");
    if (h->connected) {
        publish_meta(h, d);
    }
    return true;
}

static bool publish_attr(ion_handle_t h, const char *local, const char *path, cJSON *value)
{
    char topic[TOPIC_LEN], dev[96];
    snprintf(dev, sizeof dev, "%s.%s", h->cfg.node_id, local);
    cJSON *m = envelope(h, "attr");
    cJSON_AddStringToObject(m, "dev", dev);
    cJSON *set = cJSON_AddObjectToObject(m, "set");
    cJSON_AddItemToObject(set, path, value);
    dev_topic(h, topic, "evt", local, "");
    return publish(h, topic, m, 1, 0);
}

bool ion_attr_bool(ion_handle_t h, const char *local, const char *path, bool v)
{
    return publish_attr(h, local, path, cJSON_CreateBool(v));
}

bool ion_attr_int(ion_handle_t h, const char *local, const char *path, long v)
{
    return publish_attr(h, local, path, cJSON_CreateNumber((double)v));
}

bool ion_attr_float(ion_handle_t h, const char *local, const char *path, double v)
{
    return publish_attr(h, local, path, cJSON_CreateNumber(v));
}

bool ion_signal(ion_handle_t h, const char *local, const char *sig, const char *data_json)
{
    char topic[TOPIC_LEN], dev[96];
    snprintf(dev, sizeof dev, "%s.%s", h->cfg.node_id, local);
    cJSON *m = envelope(h, "signal");
    cJSON_AddStringToObject(m, "dev", dev);
    cJSON_AddStringToObject(m, "sig", sig);
    if (data_json) {
        cJSON *data = cJSON_Parse(data_json);
        if (data) {
            cJSON_AddItemToObject(m, "data", data);
        }
    }
    dev_topic(h, topic, "evt", local, "");
    return publish(h, topic, m, 1, 0);
}
