/*
 * Ion node SDK for ESP-IDF (constrained profile of protocol v1).
 *
 * Implements: status + Last Will, manifest, meta, attr events, signals,
 * actions and acks, sys sync. JSON encoding (cJSON).
 */
#pragma once

#include <stdbool.h>
#include "cJSON.h"

#ifdef __cplusplus
extern "C" {
#endif

/* Ack error codes returned by an action callback. */
typedef enum {
    ION_OK = 0,
    ION_ERR_UNKNOWN_COMMAND,
    ION_ERR_BAD_ARGS,
    ION_ERR_UNREACHABLE,
    ION_ERR_BUSY,
    ION_ERR_INTERNAL,
} ion_err_t;

/* Called for each action addressed to one of the node's devices.
 * cmd is "cap.command" (e.g. "onoff.on"), args may be NULL.
 * Report the new state with ion_attr_*() before or after returning. */
typedef ion_err_t (*ion_action_cb)(const char *local, const char *cmd, const cJSON *args, void *ctx);

typedef struct {
    const char *broker_uri;  /* "mqtt://192.168.1.10:1883" */
    const char *node_id;     /* "esp32-cave" */
    const char *password;    /* node password, or NULL */
    const char *prefix;      /* topic prefix, NULL = "ion" */
    const char *kind;        /* connector kind, e.g. "esp32" */
    const char *version;     /* firmware version */
    ion_action_cb on_action;
    void *ctx;
} ion_config_t;

typedef struct ion *ion_handle_t;

/* Declare a device before or after ion_start(). caps_json is the "caps"
 * object of the meta message, e.g. "{\"onoff\":{}}". Strings are copied. */
bool ion_add_device(ion_handle_t h, const char *local, const char *name, const char *caps_json);

/* Create the client and connect (reconnects automatically). */
ion_handle_t ion_init(const ion_config_t *cfg);
bool ion_start(ion_handle_t h);

/* Report one attribute value, e.g. ("0", "temperature.value", 21.5). */
bool ion_attr_bool(ion_handle_t h, const char *local, const char *path, bool v);
bool ion_attr_int(ion_handle_t h, const char *local, const char *path, long v);
bool ion_attr_float(ion_handle_t h, const char *local, const char *path, double v);

/* Report a signal; data_json may be NULL, e.g. "{\"button\":1,\"kind\":\"long\"}". */
bool ion_signal(ion_handle_t h, const char *local, const char *sig, const char *data_json);

#ifdef __cplusplus
}
#endif
