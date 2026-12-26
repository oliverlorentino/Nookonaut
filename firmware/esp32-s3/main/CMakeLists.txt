idf_component_register(SRCS "board.cpp" "network.cpp" "codec.cpp" "control.cpp" "wire.cpp" "../deps/pololu/VL53L0X.cpp"
  INCLUDE_DIRS "." "../deps/pololu"
  REQUIRES esp_wifi esp_netif esp_timer driver esp_event esp_partition esp_websocket_client json nvs_flash)
