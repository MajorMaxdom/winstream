// Safety net, loaded before everything else and independent of it: if the page cannot start (broken version, or the
// server restarted while it was loading), it says so and reloads as soon as the server answers. Otherwise a browser
// would be stuck on a dead page, because the normal reconnecting lives in app.js.
(() => {
  let started = false, failed = false;
  window.winstreamStarted = () => { started = true; }; // called by app.js at its very end
  const check = () => {
    if (started || failed) return;
    failed = true;
    document.getElementById("status").dataset.state = "error";
    document.getElementById("status-text").textContent = "Page did not start";
    document.getElementById("message-text").textContent = "This page could not start. It tries again every 10 seconds, no need to do anything.";
    document.getElementById("message").hidden = false;
    setInterval(() => {
      fetch("healthz", { cache: "no-store" }).then(() => location.reload()).catch(() => {}); // any answer will do
    }, 10000);
  };
  addEventListener("load", () => setTimeout(check, 1000)); // modules are loaded by then
  setTimeout(check, 30000);
})();
