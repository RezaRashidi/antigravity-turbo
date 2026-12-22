(function () {
  'use strict';
  // Settings live natively inside Turbo Settings -> Providers -> Media & Voice
  // (05b_media_voice_tab.js) using Antigravity's native design system.
  // No floating corner pill is mounted.
  if (typeof window !== 'undefined') {
    window.__ANTIGRAVITY_MEDIA_VOICE_ACTIVE__ = true;
    window.__antigravityMountMediaVoice = function () {
      window.__ANTIGRAVITY_MEDIA_VOICE_ACTIVE__ = true;
    };
  }
})();
