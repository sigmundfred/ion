/*
 * Example Ion node: one relay (onoff) and one simulated temperature sensor.
 * Device "0" = relay, device "1" = temperature.
 */
#include <string.h>

#include "ion.h"
#include "driver/gpio.h"
#include "esp_event.h"
#include "esp_log.h"
#include "esp_netif.h"
#include "esp_random.h"
#include "freertos/FreeRTOS.h"
#include "freertos/task.h"
#include "nvs_flash.h"
#include "protocol_examples_common.h"

static const char *TAG = "app";
static ion_handle_t node;
static bool relay_on;

static void set_relay(bool on)
{
    relay_on = on;
    gpio_set_level(CONFIG_ION_RELAY_GPIO, on);
    ion_attr_bool(node, "0", "onoff.on", on);
}

static ion_err_t on_action(const char *local, const char *cmd, const cJSON *args, void *ctx)
{
    if (strcmp(local, "0") != 0) {
        return ION_ERR_UNKNOWN_COMMAND;
    }
    if (strcmp(cmd, "onoff.on") == 0) {
        set_relay(true);
    } else if (strcmp(cmd, "onoff.off") == 0) {
        set_relay(false);
    } else if (strcmp(cmd, "onoff.toggle") == 0) {
        set_relay(!relay_on);
    } else {
        return ION_ERR_UNKNOWN_COMMAND;
    }
    return ION_OK;
}

void app_main(void)
{
    ESP_ERROR_CHECK(nvs_flash_init());
    ESP_ERROR_CHECK(esp_netif_init());
    ESP_ERROR_CHECK(esp_event_loop_create_default());
    ESP_ERROR_CHECK(example_connect());

    gpio_reset_pin(CONFIG_ION_RELAY_GPIO);
    gpio_set_direction(CONFIG_ION_RELAY_GPIO, GPIO_MODE_OUTPUT);

    ion_config_t cfg = {
        .broker_uri = CONFIG_ION_BROKER_URI,
        .node_id = CONFIG_ION_NODE_ID,
        .password = strlen(CONFIG_ION_PASSWORD) ? CONFIG_ION_PASSWORD : NULL,
        .kind = "esp32",
        .version = "0.1.0",
        .on_action = on_action,
    };
    node = ion_init(&cfg);
    ion_add_device(node, "0", "Relais ESP32", "{\"onoff\":{}}");
    ion_add_device(node, "1", "Température ESP32", "{\"temperature\":{}}");
    ion_start(node);

    for (;;) {
        /* Replace with a real sensor reading. */
        double t = 19.0 + (esp_random() % 40) / 10.0;
        ion_attr_float(node, "1", "temperature.value", t);
        ESP_LOGI(TAG, "temperature %.1f", t);
        vTaskDelay(pdMS_TO_TICKS(30000));
    }
}
