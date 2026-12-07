// report.js — the page's "What they can see" and "Shrink your footprint" sections.
// Displays, never scores: each line shows its own state and who can see it.
// The line list is fixed, so a line the browser hides still appears, as "hidden".
// All text goes in through textContent, because the values come from the browser.

// ── Lines ────────────────────────────────────────────────────────────────

// Builds one report line from one signal
function line(id, label, observer, reading, text, phrase) {
    return {
        id: id,
        label: label,
        observer: observer,          // the group the line appears under
        state: reading.state,
        text: text,                  // ignored when the state is hidden
        clue: reading.clue,
        phrase: phrase               // this line's part of the closing sentence
    };
}

// An IP line. With no address it reads "none": still visible (any site learns that
// too), but it adds nothing to the closing sentence and needs no fix.
function ipLine(id, label, reading, phrase) {
    if (reading.state === "visible" && reading.value === null) {
        return line(id, label, "Any site", reading, "none", null);
    }
    return line(id, label, "Any site", reading, reading.value, phrase);
}

// OS and browser share a line, so the line takes its state from the pair
function osBrowserLine(os, browser) {
    let reading = os;
    if (os.state === "hidden") {
        reading = browser;           // a hidden OS mustn't hide a browser name we did read
    }
    let text = "";
    if (os.value !== null) {
        text = os.value;
    }
    if (browser.value !== null) {
        if (text !== "") {
            text += ", ";
        }
        text += browser.value;
    }
    return line("osBrowser", "OS + browser", "Any site", reading, text, "your system");
}

function screenText(value) {
    if (value === null) {
        return "";
    }
    return value.width + "x" + value.height + " at " + value.ratio.toFixed(2) + "x";
}

function gpuText(value) {
    if (value === null) {
        return "";
    }
    return value.group + " (reported as " + value.renderer + ")";
}

function appearanceText(value) {
    let text = "light mode";
    if (value.dark) {
        text = "dark mode";
    }
    if (value.reducedMotion) {
        text += ", reduced motion";
    }
    return text;
}

function privacyText(value) {
    let text = "GPC off";
    if (value.gpc) {
        text = "GPC on";
    }
    if (value.dnt) {
        text += ", DNT on";
    } else {
        text += ", DNT off";
    }
    return text;
}

function adBlockerText(value) {
    if (value === true) {
        return "detected";
    }
    return "none detected";          // DNS-level blockers can't be seen, so never just "none"
}

function webRtcText(value) {
    if (value === null) {
        return "";
    }
    return value.join(", ");
}

function languagesText(value) {
    return value.join(", ");
}

// "en-US, 12-hour clock, 1,234.5"
function formatsText(value) {
    let text = value.locale;
    if (value.clock !== null) {
        text += ", " + value.clock + " clock";
    }
    text += ", " + value.number;
    return text;
}

// "38 installed, e.g. Google US English, Google UK English Female, ..."
function voicesText(value) {
    if (value === null) {
        return "";
    }
    const examples = value.slice(0, 3);          // the first three names are enough to show the idea
    let text = value.length.toLocaleString() + " installed, e.g. " + examples.join(", ");
    if (value.length > 3) {
        text += ", ...";
    }
    return text;
}

// "24-bit, sRGB, no HDR"
function colourText(value) {
    let text = value.depth + "-bit, " + value.gamut;
    if (value.hdr) {
        text += ", HDR";
    } else {
        text += ", no HDR";
    }
    return text;
}

// e.g. "mouse or trackpad", "mouse or trackpad and 5 touch points reported",
// "mouse or trackpad, touch input and 10 touch points reported".
// Touch items end in "reported": they're the browser's claim, not proof of a touchscreen.
// Chromium claims touch input and Linux browsers count touchpad fingers even on a
// touchpad-only laptop (see readPointer in signals.js).
function pointerText(value) {
    const parts = [];
    if (value.fine) {
        parts.push("mouse or trackpad");
    }
    if (value.coarse) {
        parts.push("touch input");
    }
    if (value.touchPoints > 0) {
        parts.push(value.touchPoints + " touch points");
    }

    if (parts.length === 0) {
        return "no pointer reported";
    }

    // joins as "a", "a and b", or "a, b and c"
    let text = parts[0];
    for (let i = 1; i < parts.length; i++) {
        if (i === parts.length - 1) {
            text += " and " + parts[i];          // the last item gets "and"
        } else {
            text += ", " + parts[i];             // the ones before it get a comma
        }
    }

    if (value.coarse || value.touchPoints > 0) {
        text += " reported";                     // once, at the end, only when touch is claimed
    }
    return text;
}

// ── Server lines ─────────────────────────────────────────────────────────
// Network, rough location and connection come from /signals/v1 (see readServer in
// signals.js). When the server answered but had nothing for a line, it reads "unknown":
// visible, with no phrase and no fix, like an IP line reading "none".

// What each network kind means, shown as the Network line's clue. The hosting check
// uses bgp.tools' list, so its clue credits them (their terms ask for credit where the
// data is shown); "isp" means neither list matched, so it credits them too.
const KIND_TEXT = {
    isp: { tag: "", clue: "Not on the hosting or Tor lists, so it looks like a home or mobile provider. Hosting list from bgp.tools." },
    hosting: { tag: ", hosting network", clue: "A hosting or cloud network: likely a VPN, proxy or server. Hosting list from bgp.tools." },
    tor: { tag: ", Tor exit", clue: "Your traffic leaves the Tor network here, so sites see Tor rather than you. From Tor's public relay list." }
};

// "T-Mobile USA, Inc. (AS21928)", plus ", hosting network" or ", Tor exit"
function networkLine(reading) {
    if (reading.state !== "visible" || reading.value === null) {
        return unknownLine("network", "Network", "Advertisers", reading);
    }
    const value = reading.value;
    let text = "AS" + value.asn;                     // an unlisted network shows its number alone
    if (value.name !== null) {
        text = value.name + " (AS" + value.asn + ")";
    }
    let clue = null;
    let phrase = "your network provider";
    if (value.kind !== null) {
        text += KIND_TEXT[value.kind].tag;
        clue = KIND_TEXT[value.kind].clue;
        if (value.kind === "tor") {
            phrase = "that you connect through a Tor exit";
        } else if (value.kind === "hosting") {
            phrase = "that you connect through a hosting network";
        }
    }
    const item = line("network", "Network", "Advertisers", reading, text, phrase);
    item.clue = clue;
    return item;
}

// Country codes as names in English, e.g. "US" -> "United States"; the code itself if the browser can't
function countryName(code) {
    try {
        return new Intl.DisplayNames(["en"], { type: "region" }).of(code);
    } catch (error) {
        return code;
    }
}

// "Pacoima, CA, United States 91331": whichever parts CloudFront gave, most specific first
function locationLine(reading) {
    if (reading.state !== "visible" || reading.value === null) {
        return unknownLine("location", "Rough location", "Advertisers", reading);
    }
    const value = reading.value;
    const parts = [];
    if (value.city !== null) {
        parts.push(value.city);
    }
    if (value.region !== null) {
        parts.push(value.region);
    }
    if (value.country !== null) {
        parts.push(countryName(value.country));
    }
    let text = parts.join(", ");
    if (value.postal !== null) {
        if (text !== "") {
            text += " ";                             // the postal code follows the place, as on an address
        }
        text += value.postal;
    }
    const item = line("location", "Rough location", "Advertisers", reading, text, "where your address places you");
    item.clue = "A guess from your IP address. Mobile carriers and VPNs often put it in the wrong place.";
    return item;
}

// Cipher names as people write them; anything else is shown as the server sent it
const CIPHER_NAMES = {
    TLS_AES_128_GCM_SHA256: "AES-128-GCM",
    TLS_AES_256_GCM_SHA384: "AES-256-GCM",
    TLS_CHACHA20_POLY1305_SHA256: "ChaCha20-Poly1305"
};

const HTTP_NAMES = { "1.0": "HTTP/1.0", "1.1": "HTTP/1.1", "2.0": "HTTP/2", "3.0": "HTTP/3" };

// TLS versions older than 1.2, which current browsers no longer offer
const OLD_TLS = ["TLSv1", "TLSv1.1"];

// "TLS 1.3, AES-128-GCM, HTTP/2"
function connectionLine(reading) {
    if (reading.state !== "visible" || reading.value === null) {
        return unknownLine("connection", "TLS + HTTP", "Attackers and bots", reading);
    }
    const value = reading.value;
    const parts = [];
    if (value.tls !== null) {
        parts.push(value.tls.replace("TLSv", "TLS "));  // "TLSv1.3" -> "TLS 1.3"
    }
    if (value.cipher !== null) {
        parts.push(CIPHER_NAMES[value.cipher] || value.cipher);
    }
    if (value.http !== null) {
        parts.push(HTTP_NAMES[value.http]);
    }
    let phrase = null;                               // a current connection says nothing worth fixing
    if (OLD_TLS.includes(value.tls)) {
        phrase = "an outdated encrypted connection";
    }
    return line("connection", "TLS + HTTP", "Attackers and bots", reading, parts.join(", "), phrase);
}

// A server line with nothing to show: pending stays pending; a visible null reads "unknown"
function unknownLine(id, label, observer, reading) {
    return line(id, label, observer, reading, "unknown", null);
}

// ── DNS resolver line ────────────────────────────────────────────────────
// Filled in after the report is drawn (see startDnsCheck in signals.js). It never
// counts toward the bloom and has no phrase, since both are settled before it arrives.

// What each resolver kind means: the tag after the name, and the line's clue
const DNS_KIND_TEXT = {
    provider: { tag: ", your provider's resolver", clue: "Your network provider's DNS resolver: it sees the name of every site you look up." },
    public: { tag: ", public resolver", clue: "A public DNS service: it, rather than your provider, sees the names you look up." },
    other: { tag: ", another network", clue: "Not your network or a known public resolver: often a VPN's or a workplace's." },
    unknown: { tag: "", clue: "This resolver's address isn't in the network list." }
};

// The added clue when a resolver passed on part of the visitor's address
const SUBNET_CLUE = " It also passed on part of your address (EDNS Client Subnet), so the sites' own DNS servers learn roughly where you are.";

// Behind a Tor exit or a hosting network (likely a VPN), lookups leave from there, so
// "your provider" is the exit's or the VPN's network, and a passed-on subnet is its
// address, not the visitor's. These replace the provider and "other" wording and the
// subnet clue.
const VIA_TEXT = {
    tor: {
        providerTag: ", the Tor exit's resolver",
        providerClue: "Tor looks up names at the exit relay, so this is the exit's resolver, not your network's.",
        otherClue: "The resolver this Tor exit uses; your own network never sees the lookup.",
        subnetClue: " It also passed on part of the Tor exit's address (EDNS Client Subnet), not yours."
    },
    hosting: {
        providerTag: ", your VPN or server's resolver",
        providerClue: "Your lookups leave from the hosting network you connect through, so its resolver handles them, not your home network's.",
        otherClue: "The resolver your VPN or server uses, not your home network's.",
        subnetClue: " It also passed on part of that network's address (EDNS Client Subnet), not your home address."
    }
};

// "tor" or "hosting" when the Network line says the visit came through one, else null
export function viaKind(network) {
    if (network.state !== "visible" || network.value === null) {
        return null;
    }
    if (network.value.kind === "tor" || network.value.kind === "hosting") {
        return network.value.kind;
    }
    return null;
}

// The line's text and clue for a final reading; via is viaKind's answer
export function dnsText(value, via) {
    if (value.status === "failed") {
        return { text: "couldn't check", clue: "The check timed out or the server couldn't answer." };
    }
    if (value.status !== "found" || value.resolvers.length === 0) {
        return { text: "no lookup arrived", clue: "Your browser or network didn't look up the test name, or answered it from a cache." };
    }
    const first = value.resolvers[0];
    let text = "unknown network";
    if (first.kind !== "unknown") {
        text = "AS" + first.asn;                     // an unlisted network shows its number alone
        if (first.name !== null) {
            text = first.name + " (AS" + first.asn + ")";
        }
    }
    let tag = DNS_KIND_TEXT[first.kind].tag;
    let clue = DNS_KIND_TEXT[first.kind].clue;
    if (via !== null && first.kind === "provider") { // the exit's or VPN's network, not the visitor's
        tag = VIA_TEXT[via].providerTag;
        clue = VIA_TEXT[via].providerClue;
    } else if (via !== null && first.kind === "other") { // the exit's or VPN's choice of resolver
        clue = VIA_TEXT[via].otherClue;
    }
    text += tag;
    const more = value.resolvers.length - 1;
    if (more === 1) {
        text += " + 1 more network";
    } else if (more > 1) {
        text += " + " + more + " more networks";
    }
    if (value.subnet && via !== null) {
        clue += VIA_TEXT[via].subnetClue;
    } else if (value.subnet) {
        clue += SUBNET_CLUE;
    }
    return { text: text, clue: clue };
}

// Whether the reading calls for the encrypted-DNS fix: the provider's resolver sees
// every lookup, and a passed-on subnet tells other servers roughly where you are.
// Never behind a Tor exit or hosting network: the lookups already leave from there.
export function dnsNeedsFix(value, via) {
    if (value === null || value.status !== "found" || via !== null) {
        return false;
    }
    if (value.subnet) {
        return true;
    }
    for (const item of value.resolvers) {
        if (item.kind === "provider") {
            return true;
        }
    }
    return false;
}

// The DNS resolver line: "checking" or pending until the answer arrives. network is
// the Network line's reading, which changes the wording behind Tor or a VPN.
function dnsLine(reading, network) {
    if (reading.state !== "visible" || reading.value === null) {
        return line("dns", "DNS resolver", "Any site", reading, "", null);
    }
    const shown = dnsText(reading.value, viaKind(network));
    const item = line("dns", "DNS resolver", "Any site", reading, shown.text, null);
    item.clue = shown.clue;
    return item;
}

// Lines left out of the bloom's counts, whatever their state
const NOT_IN_BLOOM = new Set(["dns"]);

// The fixed list of 22 lines, in page order. Lines are grouped by observer, so a new
// line goes inside its group, not at the end.
export function buildLines(signals) {
    return [
        // every server you connect to sees these, so they lead the "Any site" group
        ipLine("ipv4", "IPv4 address", signals.ipv4, "your network and rough location"),
        ipLine("ipv6", "IPv6 address", signals.ipv6, "an address block that belongs to your network alone"),
        dnsLine(signals.dns, signals.network),
        osBrowserLine(signals.os, signals.browser),
        line("timezone", "Timezone", "Any site", signals.timezone,
            signals.timezone.value, "roughly where you are"),
        line("formats", "Date + number format", "Any site", signals.formats,
            formatsText(signals.formats.value), "how your region writes times and numbers"),
        line("languages", "Languages", "Any site", signals.languages,
            languagesText(signals.languages.value), "the languages you read"),
        line("speechVoices", "Speech voices", "Any site", signals.speechVoices,
            voicesText(signals.speechVoices.value), "the voices installed on your system"),
        line("screen", "Screen", "Any site", signals.screen,
            screenText(signals.screen.value), "your screen"),
        line("colour", "Colour", "Any site", signals.colour,
            colourText(signals.colour.value), "your display's colour range"),
        line("pointer", "Pointer", "Any site", signals.pointer,
            pointerText(signals.pointer.value), "whether you use touch or a mouse"),
        line("cores", "CPU cores", "Any site", signals.cores,
            signals.cores.value, "your processor"),
        line("gpu", "GPU", "Any site", signals.gpu,
            gpuText(signals.gpu.value), "your graphics hardware"),
        line("appearance", "Appearance", "Any site", signals.appearance,
            appearanceText(signals.appearance.value), "your display preferences"),
        line("privacySignals", "Privacy signals", "Advertisers", signals.privacySignals,
            privacyText(signals.privacySignals.value), "whether you ask not to be tracked"),
        line("adBlocker", "Ad blocker", "Advertisers", signals.adBlocker,
            adBlockerText(signals.adBlocker.value), "whether you block ads"),
        line("canvas", "Canvas fingerprint", "Advertisers", signals.canvas,
            signals.canvas.value, "a drawing test that helps tell this device from others"),
        line("audio", "Audio fingerprint", "Advertisers", signals.audio,
            signals.audio.value, "a sound test that does the same"),
        networkLine(signals.network),
        locationLine(signals.location),
        line("webrtc", "WebRTC local address", "Attackers and bots", signals.webrtc,
            webRtcText(signals.webrtc.value), "your local network address"),
        connectionLine(signals.connection)
    ];
}

// The bloom's total: every line except placeholders and the DNS line. A pending line
// isn't really hidden, so counting it would shrink every visitor's bloom for no reason.
export function countReal(lines) {
    let count = 0;
    for (const item of lines) {
        if (item.state !== "pending" && !NOT_IN_BLOOM.has(item.id)) {
            count += 1;
        }
    }
    return count;
}

// The bloom's input: visible lines, leaving out any a previewed fix would hide
export function countVisible(lines, previewHidden) {
    let count = 0;
    for (const item of lines) {
        if (item.state === "visible" && !previewHidden.has(item.id) && !NOT_IN_BLOOM.has(item.id)) {
            count += 1;
        }
    }
    return count;
}

// "what these lines add up to": built only from visible lines, and with no number
function closingText(lines) {
    const phrases = [];
    for (const item of lines) {
        if (item.state === "visible" && item.phrase !== null) {
            phrases.push(item.phrase);   // an IP line reading "none" has no phrase
        }
    }
    if (phrases.length === 0) {
        return "Together, these lines show very little about you.";
    }
    return "Together, these lines show " + phrases.join("; ") + ".";
}

// ── Fixes ────────────────────────────────────────────────────────────────

// hides: the lines a preview greys out. An empty list gets no preview, because that
// fix changes what a line says rather than hiding it. Fix wording is a first draft.
const FIXES = {
    resistFingerprinting: {
        title: "Turn on resistFingerprinting",
        how: "In Firefox-based browsers, set privacy.resistFingerprinting to true in about:config. LibreWolf has it on already. Some sites will break, and your timezone will read as Iceland's (UTC+0).",
        hides: ["timezone", "formats", "screen", "colour", "pointer", "cores", "gpu", "appearance", "canvas"]
    },
    torBrowser: {
        title: "Use Tor Browser for private browsing",
        how: "Your OS and browser family can't be fully hidden, but Tor Browser makes you look like every other Tor user, turns off speech voices, and also hides your IP address.",
        hides: ["timezone", "formats", "speechVoices", "screen", "colour", "pointer", "cores", "gpu", "appearance", "canvas"]
    },
    audioNoise: {
        title: "Use a browser that adds noise to audio reads",
        how: "Brave changes the audio test's result slightly for each site and session, so the fingerprint can't link your visits together.",
        hides: ["audio"]
    },
    globalPrivacyControl: {
        title: "Turn on Global Privacy Control",
        how: "In Firefox-based browsers, it's in Settings under Privacy. Brave has it on already. It asks sites not to sell or share your data.",
        hides: []
    },
    adBlocker: {
        title: "Install uBlock Origin",
        how: "It blocks requests to ad and tracking servers, which cuts down what those companies can collect about you across sites.",
        hides: []
    },
    vpn: {
        title: "Use a VPN or Tor Browser",
        how: "Every site you visit sees the address your traffic comes from. Behind a VPN or Tor, that's the VPN's or Tor's address rather than your home or phone network, so it no longer points to your provider or rough location.",
        hides: []
    },
    webrtc: {
        title: "Stop WebRTC sharing your local address",
        how: "In uBlock Origin's settings, tick \"Prevent WebRTC from leaking local IP addresses\".",
        hides: ["webrtc"]
    },
    encryptedDns: {
        title: "Use encrypted DNS",
        how: "Turn on your browser's secure DNS (DNS over HTTPS) with a provider you trust, or set encrypted DNS for your whole device. Your lookups then go to that provider, encrypted, rather than through your network's resolver, and it doesn't pass on part of your address. A VPN also moves your lookups to its own resolver.",
        hides: []
    },
    updateBrowser: {
        title: "Update your browser",
        how: "Your browser connected with a TLS version older than 1.2, which current browsers no longer use. An update brings newer, safer encryption.",
        hides: []
    }
};

// Which fix answers which line. Lines not listed here have their fix chosen below.
const FIX_FOR_LINE = {
    ipv4: "vpn",
    ipv6: "vpn",
    osBrowser: "torBrowser",
    languages: "torBrowser",
    speechVoices: "torBrowser",
    timezone: "resistFingerprinting",
    formats: "resistFingerprinting",
    screen: "resistFingerprinting",
    colour: "resistFingerprinting",
    pointer: "resistFingerprinting",
    cores: "resistFingerprinting",
    gpu: "resistFingerprinting",
    appearance: "resistFingerprinting",
    canvas: "resistFingerprinting",
    audio: "audioNoise",
    webrtc: "webrtc",
    network: "vpn",
    location: "vpn",
    connection: "updateBrowser"
};

// Lists each needed fix once, in line order
export function buildFixes(signals, lines) {
    const needed = [];

    function add(name) {
        if (!needed.includes(FIXES[name])) {
            needed.push(FIXES[name]);
        }
    }

    for (const item of lines) {
        if (item.state === "visible" && item.phrase !== null && FIX_FOR_LINE[item.id] !== undefined) {
            add(FIX_FOR_LINE[item.id]);
        }
    }

    // these two lines are findings because of what they say, not their state:
    // a hidden ad-blocker value is null, so it doesn't trigger the fix
    if (signals.privacySignals.value.gpc === false) {
        add("globalPrivacyControl");
    }
    if (signals.adBlocker.value === false) {
        add("adBlocker");
    }
    return needed;
}

// ── Page ─────────────────────────────────────────────────────────────────

// makes an element with its text already set
function element(tag, className, text) {
    const item = document.createElement(tag);
    item.className = className;
    item.textContent = text;
    return item;
}

// the tag and value shown for one line; spoofing is worded as "looks spoofed", never as fact
function lineRow(item) {
    const row = element("p", "line", "");
    row.appendChild(element("span", "label", item.label + ": "));

    if (item.state === "hidden") {
        row.appendChild(element("span", "tag-hidden", "hidden"));
    } else if (item.state === "pending") {
        row.appendChild(element("span", "tag-pending", "coming soon"));   // placeholder line
    } else if (item.state === "checking") {
        row.appendChild(element("span", "tag-pending", "checking…"));     // answer still on the way
    } else {
        row.appendChild(document.createTextNode(String(item.text)));
        if (item.state === "spoofed") {
            row.appendChild(element("span", "tag-spoofed", " looks spoofed"));
        }
    }
    if (item.clue !== null) {
        row.appendChild(element("span", "clue", " (" + item.clue + ")"));
    }
    return row;
}

// Draws the lines into container, beside the flower, and everything else into below.
// onPreview(count) runs on every toggle, even if the count stays the same: regrowing
// the flower each time is deliberate. Returns the visible-line count for the bloom and
// updateDns(reading), which redraws the DNS line and adds its fix when needed.
export function renderReport(container, below, signals, onPreview) {
    const lines = buildLines(signals);
    const fixes = buildFixes(signals, lines);
    const rows = {};                   // finds a line's row by its id, for greying out
    const activeFixes = new Set();     // the fixes currently previewed

    container.textContent = "";        // removes any earlier report
    container.appendChild(element("h2", "", "What they can see"));

    let observer = null;
    for (const item of lines) {
        if (item.observer !== observer) {
            observer = item.observer;  // lines are in group order, so a change starts a new group
            container.appendChild(element("h3", "", observer));
        }
        const row = lineRow(item);
        rows[item.id] = row;
        container.appendChild(row);
    }

    below.textContent = "";            // removes any earlier summary and fixes
    below.appendChild(element("p", "closing", closingText(lines)));
    below.appendChild(element("p", "note",
        "This is only what any website can see by itself. Advertisers also combine it with cross-site cookies, data brokers and accounts you're logged in to, which this page can't show."));

    // works out which lines are hidden by the ticked fixes, then updates the page and the flower
    function refresh() {
        const previewHidden = new Set();
        for (const fix of activeFixes) {
            for (const id of fix.hides) {
                previewHidden.add(id);
            }
        }
        for (const item of lines) {
            rows[item.id].classList.toggle("previewed", previewHidden.has(item.id));
        }
        onPreview(countVisible(lines, previewHidden));
    }

    below.appendChild(element("h2", "", "Shrink your footprint"));
    let nothingToFix = null;           // the "nothing to fix" note, removed if a fix arrives later
    if (fixes.length === 0) {
        nothingToFix = element("p", "", "There's nothing to fix on this list.");
        below.appendChild(nothingToFix);
    }
    for (const fix of fixes) {
        addFix(fix);
    }

    // one fix block, with a preview box when the fix hides lines
    function addFix(fix) {
        const block = element("div", "fix", "");
        block.appendChild(element("h3", "", fix.title));
        block.appendChild(element("p", "", fix.how));

        if (fix.hides.length > 0) {
            const label = element("label", "preview", "");
            const box = document.createElement("input");
            box.type = "checkbox";
            box.addEventListener("change", function () {
                if (box.checked) {
                    activeFixes.add(fix);
                } else {
                    activeFixes.delete(fix);
                }
                refresh();
            });
            label.appendChild(box);
            label.appendChild(document.createTextNode(" preview this fix"));
            block.appendChild(label);
        }
        below.appendChild(block);
    }

    // the DNS answer arrived: redraw its row, and add the fix if it calls for one
    function updateDns(reading) {
        const index = lines.findIndex(function (item) {
            return item.id === "dns";
        });
        const item = dnsLine(reading, signals.network);
        lines[index] = item;                       // previews keep using the current line
        const row = lineRow(item);
        rows.dns.replaceWith(row);
        rows.dns = row;
        if (dnsNeedsFix(reading.value, viaKind(signals.network)) && !fixes.includes(FIXES.encryptedDns)) {
            fixes.push(FIXES.encryptedDns);
            if (nothingToFix !== null) {
                nothingToFix.remove();             // there is something to fix now
                nothingToFix = null;
            }
            addFix(FIXES.encryptedDns);
        }
    }

    return { visible: countVisible(lines, new Set()), updateDns: updateDns };
}
