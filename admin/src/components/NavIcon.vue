<script setup lang="ts">
export type NavIconName =
  | 'overview'
  | 'nodes'
  | 'subscribers'
  | 'sdk_node_config'
  | 'channel_apps'
  | 'sdk_services'
  | 'event_catalog'
  | 'event_records'
  | 'chat_monitor'
  | 'orders'
  | 'platform_simulator'
  | 'analytics_realtime'
  | 'analytics_dashboard'
  | 'analytics_retention'
  | 'analytics_ltv'
  | 'analytics_revenue'
  | 'analytics_behavior'
  | 'analytics_dictionary'
  | 'about'
  | 'api_doc'
  | 'ops_doc'
  | 'refresh'
  | 'logout'
  | 'collapse'
  | 'expand'
  | 'shield'

defineProps<{ name: NavIconName }>()
</script>

<template>
  <svg
    class="mp-icon"
    viewBox="0 0 20 20"
    fill="none"
    stroke="currentColor"
    stroke-width="1.65"
    stroke-linecap="round"
    stroke-linejoin="round"
    aria-hidden="true"
  >
    <template v-if="name === 'overview'">
      <rect x="3" y="3" width="6" height="6" rx="1.4" />
      <rect x="11" y="3" width="6" height="6" rx="1.4" />
      <rect x="3" y="11" width="6" height="6" rx="1.4" />
      <rect x="11" y="11" width="6" height="6" rx="1.4" />
    </template>
    <template v-else-if="name === 'nodes'">
      <rect x="3" y="3" width="5" height="4.5" rx="1" />
      <rect x="12" y="3.5" width="5" height="4" rx="1" />
      <rect x="12" y="12.5" width="5" height="4" rx="1" />
      <path d="M5.5 7.5V14.5H12" />
      <path d="M5.5 5.5H12" />
    </template>
    <template v-else-if="name === 'subscribers'">
      <circle cx="5" cy="10" r="2.2" />
      <circle cx="15" cy="5" r="2.2" />
      <circle cx="15" cy="15" r="2.2" />
      <path d="M7 9L13 6" />
      <path d="M7 11L13 14" />
    </template>
    <template v-else-if="name === 'sdk_node_config'">
      <path d="M4 6H16" />
      <path d="M4 10H16" />
      <path d="M4 14H16" />
      <circle cx="7.5" cy="6" r="1.6" fill="currentColor" />
      <circle cx="13" cy="10" r="1.6" fill="currentColor" />
      <circle cx="8.5" cy="14" r="1.6" fill="currentColor" />
    </template>
    <template v-else-if="name === 'channel_apps'">
      <path d="M10 2.8L16.5 6.4L10 10L3.5 6.4L10 2.8Z" />
      <path d="M3.5 10L10 13.6L16.5 10" />
      <path d="M3.5 13.6L10 17.2L16.5 13.6" />
    </template>
    <template v-else-if="name === 'sdk_services'">
      <rect x="5" y="5" width="10" height="10" rx="1.6" />
      <rect x="8" y="8" width="4" height="4" rx="0.6" />
      <path d="M8 2.5V5M12 2.5V5M8 15V17.5M12 15V17.5M2.5 8H5M2.5 12H5M15 8H17.5M15 12H17.5" />
    </template>
    <template v-else-if="name === 'event_catalog'">
      <circle cx="5.5" cy="5" r="2" />
      <circle cx="5.5" cy="15" r="2" />
      <circle cx="14.5" cy="10" r="2" />
      <path d="M5.5 7V13" />
      <path d="M7.3 5.7C10.5 6.3 11.2 8.2 12.6 9.3" />
    </template>
    <template v-else-if="name === 'event_records'">
      <path d="M4 5.5H16" />
      <path d="M4 10H11" />
      <path d="M4 14.5H9.5" />
      <circle cx="14.5" cy="13.5" r="3" />
      <path d="M14.5 12.2V13.7L15.6 14.4" />
    </template>
    <template v-else-if="name === 'chat_monitor'">
      <path d="M3.5 5.2C3.5 4.2 4.3 3.5 5.3 3.5H14.7C15.7 3.5 16.5 4.2 16.5 5.2V11.8C16.5 12.8 15.7 13.5 14.7 13.5H8L4.5 16.5V13.5H5.3C4.3 13.5 3.5 12.8 3.5 11.8V5.2Z" />
      <path d="M6.8 7.5H13.2" />
      <path d="M6.8 10.2H10.8" />
    </template>
    <template v-else-if="name === 'orders'">
      <path d="M5 3H15V17L13 15.6L11 17L9 15.6L7 17L5 15.6V3Z" />
      <path d="M7.5 7.2H12.5" />
      <path d="M7.5 10.2H12.5" />
      <path d="M7.5 13H10.5" />
    </template>
    <template v-else-if="name === 'platform_simulator'">
      <rect x="3" y="4" width="14" height="12" rx="1.8" />
      <path d="M6.5 8.2L9 10.2L6.5 12.2" />
      <path d="M10.5 12.2H13.5" />
    </template>
    <template v-else-if="name === 'analytics_realtime'">
      <path d="M2.5 10H5.5L7.5 4.8L10.2 15.2L12.5 8.2L14 10H17.5" />
    </template>
    <template v-else-if="name === 'analytics_dashboard'">
      <path d="M3 16.5H17" />
      <rect x="4.2" y="10" width="2.8" height="6.5" rx="0.6" />
      <rect x="8.6" y="6.5" width="2.8" height="10" rx="0.6" />
      <rect x="13" y="3.5" width="2.8" height="13" rx="0.6" />
    </template>
    <template v-else-if="name === 'analytics_retention'">
      <rect x="3" y="3" width="4" height="4" rx="0.6" fill="currentColor" opacity="0.9" />
      <rect x="8" y="3" width="4" height="4" rx="0.6" fill="currentColor" opacity="0.55" />
      <rect x="13" y="3" width="4" height="4" rx="0.6" fill="currentColor" opacity="0.28" />
      <rect x="3" y="8" width="4" height="4" rx="0.6" fill="currentColor" opacity="0.7" />
      <rect x="8" y="8" width="4" height="4" rx="0.6" fill="currentColor" opacity="0.4" />
      <rect x="3" y="13" width="4" height="4" rx="0.6" fill="currentColor" opacity="0.5" />
    </template>
    <template v-else-if="name === 'analytics_ltv'">
      <path d="M3 16.5H17" />
      <path d="M3.5 13L8 9.2L11.2 11.4L16.5 4.8" />
      <path d="M13 4.8H16.5V8.3" />
    </template>
    <template v-else-if="name === 'analytics_revenue'">
      <circle cx="10" cy="10" r="6.8" />
      <path d="M10 3.2V10L14.8 14.8" />
      <path d="M10 10H16.8" />
    </template>
    <template v-else-if="name === 'analytics_behavior'">
      <path d="M3 4.2H17L12 10.6V15.8L8 14V10.6L3 4.2Z" />
    </template>
    <template v-else-if="name === 'analytics_dictionary'">
      <path d="M4.5 3.2H13.5C14.6 3.2 15.5 4.1 15.5 5.2V16.8H6C5.2 16.8 4.5 16.1 4.5 15.3V3.2Z" />
      <path d="M7.2 7H12.8" />
      <path d="M7.2 10H12.8" />
      <path d="M7.2 13H10.6" />
    </template>
    <template v-else-if="name === 'about'">
      <circle cx="10" cy="10" r="7" />
      <path d="M10 9V13.8" />
      <circle cx="10" cy="6.4" r="0.6" fill="currentColor" stroke="none" />
    </template>
    <template v-else-if="name === 'api_doc'">
      <path d="M3.5 4.5C5.5 3.8 8 4 10 5.3C12 4 14.5 3.8 16.5 4.5V15.5C14.5 14.8 12 15 10 16.3C8 15 5.5 14.8 3.5 15.5V4.5Z" />
      <path d="M10 5.3V16.3" />
    </template>
    <template v-else-if="name === 'ops_doc'">
      <path d="M5.5 3H11.8L15 6.2V16.5C15 17 14.6 17.4 14.1 17.4H5.5C5 17.4 4.6 17 4.6 16.5V3.9C4.6 3.4 5 3 5.5 3Z" />
      <path d="M11.5 3V6.5H15" />
      <path d="M7.5 10H12.5" />
      <path d="M7.5 13H12.5" />
    </template>
    <template v-else-if="name === 'refresh'">
      <path d="M16 9.5A6 6 0 1 1 14.2 5.2" />
      <path d="M16 3.8V6.8H13" />
    </template>
    <template v-else-if="name === 'logout'">
      <path d="M8 3.5H5C4.2 3.5 3.5 4.2 3.5 5V15C3.5 15.8 4.2 16.5 5 16.5H8" />
      <path d="M12.5 6.8L16 10L12.5 13.2" />
      <path d="M7.5 10H15.8" />
    </template>
    <template v-else-if="name === 'collapse'">
      <path d="M11 5.5L6.5 10L11 14.5" />
      <path d="M15.5 5.5L11 10L15.5 14.5" />
    </template>
    <template v-else-if="name === 'expand'">
      <path d="M4.5 5.5L9 10L4.5 14.5" />
      <path d="M9 5.5L13.5 10L9 14.5" />
    </template>
    <template v-else-if="name === 'shield'">
      <path d="M10 2.8L15.8 5.1V9.7C15.8 13.3 13.4 16 10 17.2C6.6 16 4.2 13.3 4.2 9.7V5.1L10 2.8Z" />
      <path d="M7.7 10L9.4 11.7L12.6 8.3" />
    </template>
  </svg>
</template>

<style scoped>
.mp-icon {
  width: 16px;
  height: 16px;
  flex-shrink: 0;
  display: inline-block;
  vertical-align: middle;
}
</style>
