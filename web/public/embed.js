/*!
 * TRIMS analytics embed. Dependency-free.
 *
 * Usage:
 *   <div data-trims-embed="dub_embed_…" data-height="420"></div>
 *   <script src="https://trims.app/embed.js" async></script>
 *
 * Each element becomes an iframe of the server-rendered widget
 * (GET /api/embed/widget?token=...). The widget page contains no script and shows
 * aggregate numbers only.
 *
 * Element attributes:
 *   data-height  iframe height in px (default 420)
 *   data-title   iframe title (default "TRIMS analytics")
 *   data-theme   "dark" for the dark widget
 * Script attribute:
 *   data-api     API origin override (default: derived from this script's origin)
 *
 * Idempotent: rendered elements are skipped, so call window.TrimsEmbed.render()
 * again after adding elements dynamically.
 */
(function () {
  "use strict";

  var RENDERED = "data-trims-rendered";
  var script = document.currentScript;

  function apiOrigin() {
    var override = script && script.getAttribute("data-api");
    if (override) return override.replace(/\/+$/, "");
    try {
      var origin = new URL(script && script.src ? script.src : "https://trims.app", window.location.href).origin;
      var host = new URL(origin).hostname;
      if (host === "trims.app" || host === "www.trims.app") return "https://api.trims.app";
      return origin;
    } catch (e) {
      return "https://api.trims.app";
    }
  }

  function renderElement(el, api) {
    if (el.hasAttribute(RENDERED)) return;
    var token = (el.getAttribute("data-trims-embed") || "").trim();
    if (!token) return;
    el.setAttribute(RENDERED, "true");

    var height = parseInt(el.getAttribute("data-height") || "", 10);
    if (!(height > 0)) height = 420;
    var theme = (el.getAttribute("data-theme") || "").toLowerCase() === "dark" ? "&theme=dark" : "";

    var iframe = document.createElement("iframe");
    iframe.setAttribute("title", el.getAttribute("data-title") || "TRIMS analytics");
    iframe.setAttribute("loading", "lazy");
    // The widget needs no script; an empty sandbox keeps it from touching the host page.
    iframe.setAttribute("sandbox", "");
    iframe.setAttribute("referrerpolicy", "no-referrer");
    iframe.style.width = "100%";
    iframe.style.height = height + "px";
    iframe.style.border = "0";
    iframe.style.display = "block";
    iframe.src = api + "/api/embed/widget?token=" + encodeURIComponent(token) + theme;
    el.appendChild(iframe);
  }

  function render(root) {
    var scope = root && root.querySelectorAll ? root : document;
    var api = apiOrigin();
    var nodes = scope.querySelectorAll("[data-trims-embed]");
    for (var i = 0; i < nodes.length; i++) renderElement(nodes[i], api);
  }

  window.TrimsEmbed = window.TrimsEmbed || { render: render };

  if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", function () { render(document); });
  } else {
    render(document);
  }
})();
