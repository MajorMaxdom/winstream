// Fehlermeldung der Anmeldung (der Server leitet mit ?e=… zurück).
const texts = { pw: "Passwort falsch.", wait: "Zu viele Fehlversuche. Bitte kurz warten." };
const text = texts[new URLSearchParams(location.search).get("e")];
if (text) {
  const p = document.getElementById("login-error");
  p.textContent = text;
  p.hidden = false;
}
