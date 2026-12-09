(function () {
  try {
    var stored = localStorage.getItem("opl-theme");
    if (stored !== "light" && stored !== "dark") {
      var legacy = localStorage.getItem("opl-netfleet-cloud-theme") || localStorage.getItem("color-scheme");
      if (legacy === "light" || legacy === "dark") {
        stored = legacy;
        localStorage.setItem("opl-theme", legacy);
      }
    }
    var prefersDark = window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches;
    var effective = stored === "light" || stored === "dark" ? stored : prefersDark ? "dark" : "light";
    document.documentElement.setAttribute("data-theme", effective);
    var meta = document.querySelector('meta[name="color-scheme"]');
    if (meta) {
      meta.content = stored === "light" || stored === "dark" ? stored : "light dark";
    }
  } catch (_err) {
    // Ignore storage access errors.
  }
})();
