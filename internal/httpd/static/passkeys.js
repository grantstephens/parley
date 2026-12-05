// Passkeys: the only script Parley serves, and it runs only on the sign-in
// page and My account. Everything else works without JavaScript, and the
// emailed sign-in link always works too.
(function () {
  "use strict";
  if (!window.PublicKeyCredential || !navigator.credentials || !window.fetch) return;

  function dec(s) {
    s = s.replace(/-/g, "+").replace(/_/g, "/");
    while (s.length % 4) s += "=";
    var bin = atob(s), out = new Uint8Array(bin.length);
    for (var i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
    return out.buffer;
  }
  function enc(buf) {
    var a = new Uint8Array(buf), s = "";
    for (var i = 0; i < a.length; i++) s += String.fromCharCode(a[i]);
    return btoa(s).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
  }
  function post(url, body, csrf) {
    var headers = { "Content-Type": "application/json" };
    if (csrf) headers["X-CSRF-Token"] = csrf;
    return fetch(url, { method: "POST", headers: headers, credentials: "same-origin", body: JSON.stringify(body || {}) })
      .then(function (r) {
        return r.json().catch(function () { return {}; }).then(function (j) {
          if (!r.ok) throw new Error(j.error || "That didn't work. Try again.");
          return j;
        });
      });
  }
  function say(box, text) { if (box) box.textContent = text; }
  function failure(box, err) {
    // Cancelling the device prompt is not an error worth shouting about.
    if (err && (err.name === "NotAllowedError" || err.name === "AbortError")) {
      say(box, "Cancelled. Nothing was changed.");
    } else if (err && err.name === "InvalidStateError") {
      say(box, "This device already has a passkey for your account.");
    } else {
      say(box, (err && err.message) || "That didn't work. Try again.");
    }
  }

  // Ask the server for options, have the device answer, send the answer back.
  function getAssertion(beginURL, finishURL, box, btn) {
    btn.disabled = true;
    say(box, "");
    post(beginURL).then(function (res) {
      var o = res.options.publicKey;
      o.challenge = dec(o.challenge);
      (o.allowCredentials || []).forEach(function (c) { c.id = dec(c.id); });
      return navigator.credentials.get({ publicKey: o }).then(function (c) {
        return post(finishURL + "?ref=" + encodeURIComponent(res.ref), {
          id: c.id, rawId: enc(c.rawId), type: c.type,
          authenticatorAttachment: c.authenticatorAttachment || undefined,
          response: {
            authenticatorData: enc(c.response.authenticatorData),
            clientDataJSON: enc(c.response.clientDataJSON),
            signature: enc(c.response.signature),
            userHandle: c.response.userHandle ? enc(c.response.userHandle) : undefined
          },
          clientExtensionResults: c.getClientExtensionResults ? c.getClientExtensionResults() : {}
        });
      });
    }).then(function (j) {
      if (typeof j.next === "string" && j.next.charAt(0) === "/" && j.next.charAt(1) !== "/") location.assign(j.next);
    }).catch(function (e) { failure(box, e); btn.disabled = false; });
  }

  function createCredential(base, form) {
    var box = form.querySelector("[data-passkey-status]");
    var csrf = form.getAttribute("data-csrf") || "";
    var name = (form.querySelector("input[name=name]") || {}).value || "";
    var btn = form.querySelector("button[type=submit]");
    btn.disabled = true;
    say(box, "");
    post(base + "/begin", {}, csrf).then(function (res) {
      var o = res.options.publicKey;
      o.challenge = dec(o.challenge);
      o.user.id = dec(o.user.id);
      (o.excludeCredentials || []).forEach(function (c) { c.id = dec(c.id); });
      return navigator.credentials.create({ publicKey: o }).then(function (c) {
        var url = base + "/finish?ref=" + encodeURIComponent(res.ref) + "&name=" + encodeURIComponent(name);
        return post(url, {
          id: c.id, rawId: enc(c.rawId), type: c.type,
          authenticatorAttachment: c.authenticatorAttachment || undefined,
          response: {
            attestationObject: enc(c.response.attestationObject),
            clientDataJSON: enc(c.response.clientDataJSON),
            transports: c.response.getTransports ? c.response.getTransports() : []
          },
          clientExtensionResults: c.getClientExtensionResults ? c.getClientExtensionResults() : {}
        }, csrf);
      });
    }).then(function () { location.reload(); })
      .catch(function (e) { failure(box, e); btn.disabled = false; });
  }

  // Show the controls only now we know this browser can use them.
  function reveal(sel, wire) {
    var el = document.querySelector(sel);
    if (!el) return;
    el.hidden = false;
    wire(el);
  }
  reveal("[data-passkey-login]", function (el) {
    var b = el.querySelector("button"), box = el.querySelector("[data-passkey-status]");
    b.addEventListener("click", function () { getAssertion("/passkeys/login/begin", "/passkeys/login/finish", box, b); });
  });
  reveal("[data-key-login]", function (el) {
    var b = el.querySelector("button"), box = el.querySelector("[data-passkey-status]");
    b.addEventListener("click", function () { getAssertion("/signin/2fa/key/begin", "/signin/2fa/key/finish", box, b); });
  });
  [["[data-passkey-add]", "/me/passkeys"], ["[data-key-add]", "/me/2fa/keys"]].forEach(function (x) {
    reveal(x[0], function (form) {
      var note = document.querySelector("[data-passkey-needjs]");
      if (note) note.hidden = true;
      form.addEventListener("submit", function (e) { e.preventDefault(); createCredential(x[1], form); });
    });
  });
})();
