// The email-cost estimator on the pricing page. Everything it knows is on the
// page already (Resend's published plans, December 2026); it sends nothing
// anywhere. Without JavaScript the form stays hidden and the examples table
// below it is the whole story.
(function () {
  "use strict";
  var form = document.getElementById("estimate");
  if (!form) return;
  var members = document.getElementById("est-members");
  var posts = document.getElementById("est-posts");
  var mode = document.getElementById("est-mode");
  var price = document.getElementById("est-price");
  var detail = document.getElementById("est-detail");
  form.hidden = false;
  form.addEventListener("submit", function (e) { e.preventDefault(); });

  function whole(input) {
    var n = parseInt(input.value, 10);
    if (!isFinite(n) || n < 0) n = 0;
    return Math.min(n, 1000000);
  }
  function commas(n) { return String(n).replace(/\B(?=(\d{3})+(?!\d))/g, ","); }
  function round(n) {
    if (n < 100) return n;
    var step = n < 1000 ? 10 : n < 10000 ? 100 : 1000;
    return Math.round(n / step) * step;
  }

  function update() {
    var m = whole(members), p = whole(posts), how = mode.value;
    // Each post arrives once. Out: one copy per member for every message, or
    // one digest per member per day (at most 30) or week (about 4).
    var out = how === "live" ? p * m : m * Math.min(p, how === "daily" ? 30 : 4);
    var emails = p + out;
    // The most an ordinary busy day can ask of the free plan's 100 a day: one
    // post to everyone, or one digest to everyone.
    var oneDay = m + 1;
    var text = "About " + commas(round(emails)) + " emails a month. ";
    var cost, plan;
    if (emails === 0) {
      price.textContent = "$0";
      detail.textContent = "Put in some members and posts.";
      return;
    }
    if (emails <= 3000 && oneDay <= 100) {
      cost = "$0"; plan = "The Resend Free plan covers it.";
      if (how === "live") {
        var most = Math.floor(100 / oneDay);
        plan += " It allows 100 emails a day, so at most " + most + (most === 1 ? " post" : " posts") + " on any one day; more would be refused until the next.";
      }
    } else if (emails <= 3000) {
      cost = "$20";
      plan = "That is under Free's 3,000 a month, but one post (or digest) to " + commas(m) + " members is " + commas(oneDay) + " emails, over Free's 100 a day. You need Resend Pro, $20 a month.";
    } else if (emails <= 50000) {
      cost = "$20"; plan = "That is over Free's 3,000 a month, so Resend Pro, $20 a month (up to 50,000 emails).";
    } else if (emails <= 100000) {
      cost = "$35"; plan = "Resend Pro with 100,000 emails, $35 a month.";
    } else {
      cost = "Over $35";
      plan = "That is more than Resend's 100,000-email Pro plan; see resend.com/pricing for larger plans.";
    }
    price.textContent = cost;
    detail.textContent = text + plan;
  }
  [members, posts, mode].forEach(function (el) {
    el.addEventListener("input", update);
    el.addEventListener("change", update);
  });
  update();
})();
