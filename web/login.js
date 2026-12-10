// Error message of the sign-in (the server redirects back with ?e=…).
const texts = { pw: "Wrong password.", wait: "Too many failed attempts. Please wait a moment." };
const text = texts[new URLSearchParams(location.search).get("e")];
if (text) {
  const p = document.getElementById("login-error");
  p.textContent = text;
  p.hidden = false;
}
