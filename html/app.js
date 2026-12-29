
// SSE vars
var reconnectFrequencySeconds = 1; // doubles every retry
var evtSource;

var baseUrl = new URL("./", document.baseURI);
function apiUrl(path) {
	return new URL(path.replace(/^\//, ""), baseUrl).toString();
}

var player = null;
var progLast = null;
var seekTimer = null;

var trackId = null;
var recentItems = [];
var currentTrack = { url: "", title: "", artist: "" };
var mediaSessionInitialized = false;

//var lastPing = new Date();

async function postData (data) {
	const response = await fetch(apiUrl("/dl"), {
		method: "POST",
		headers: { "Content-Type": "application/json" },
		body: JSON.stringify(data)
	});
	if (!response.ok) {
		let message = `Response status: ${response.status}`;
		try {
			const body = (await response.text()).trim();
			if (body) {
				message = body;
			}
		} catch (e) {
			// keep the status message
		}
		throw new Error(message);
	}
}

function storageGetJSON(key) {
	try {
		const raw = localStorage.getItem(key);
		return raw ? JSON.parse(raw) : null;
	} catch (e) {
		console.warn("Unable to read local storage", key, e);
		return null;
	}
}

function storageSetJSON(key, value) {
	try {
		localStorage.setItem(key, JSON.stringify(value));
	} catch (e) {
		console.warn("Unable to write local storage", key, e);
	}
}

$(function(){

	setupEventSource();

	loadRecent();

	const url = new URL(window.location);
	const searchParams = new URLSearchParams(url.search);
	var inputURL = searchParams.get('url');
	if (inputURL) {
		$("#url").val(inputURL);
	}

	$("#url").on('paste', function(e) {
		let data = e.originalEvent.clipboardData.getData('Text');
		searchParams.set('url', data);
		url.search = searchParams;
		window.history.pushState('newUrl', '', url);
	});

	function showClientError(message) {
		$("#output").show();
		let $job = $('<div>', { class: 'job' });
		$('<div>', { class: 'status' }).text("Error: " + message).appendTo($job);
		$job.prependTo('#output');
	}

	$("#go-button").click(async function () {
		let $url = $("#url");
		let inputURL = $url.val().trim();
		if (!inputURL) {
			return;
		}
		$("#spinner").show();
		$("#progress-bar > span").css("width", "0%")
			.text("0%");
		try {
			await postData({ url: inputURL });
			$url.val('');
		} catch (error) {
			$("#spinner").hide();
			showClientError(error.message);
		}
	});

	$("#searchbox span").click(function() {
		$("#url").val('');
	});

	$("#recent_header #controls").click(async function() {
		let $selected = $(".recent_url.selected");
		let urls = [];
		$selected.each(function() {
			urls.push($(this).find(".stream_play").data("stream_url"));
		});

		if (urls.length > 0) {
			try {
				await postData({ delete_urls: urls });
				$selected.remove();
				$("#controls").hide();
				loadRecent();
			} catch (error) {
				showClientError(error.message);
			}
		}
	});

	function updateJob (msg) {
		let $job = $('#job-' + msg.Value.Id);
		if ($job.length == 0) {
			$job = $('<div>', { id: 'job-' + msg.Value.Id, class: 'job' }).appendTo('#output');
			$('<div>', { class: 'progress-bar', html: '<span>0%</span>' }).appendTo($job);
			$('<div>', {
				class: 'details', html:
					'<label>Video Title:</label><span class="title"></span>' +
					'<br>' +
					'<label>ETA:</label><span class="eta"></span>' +
					'<br>' +
					'<label>Size:</label><span class="filesize"></span>' +
					'<div class="status"></div>'
			}).appendTo($job);
		}

		if (!('Title' in msg.Value)) {
			return $job;
		}

		let title = msg.Value.Title;

		let fileSize = '';
		if ('FileSize' in msg.Value) {
			let bytes = msg.Value.FileSize;
			if( bytes == 0 && 'Progress' in msg.Value) {
				bytes = msg.Value.Progress.FileSize;
			}
			fileSize = (bytes / 1024 / 1024).toFixed(2) + " MB";
		}

		let eta = '';
		let pct = 0;
		if ('Progress' in msg.Value) {
			pct = msg.Value.Progress.Pct > 100 ? 100 : msg.Value.Progress.Pct;
			eta = msg.Value.Progress.ETA;
		}

		$job.find('.title').text(title);
		$job.find('.progress-bar > span').css("width", pct + "%")
			.text(pct.toFixed(1) + "%");
		$job.find('.eta').text(eta);
		$job.find('.filesize').text(fileSize);

		return $job
	}

	function msgHandler(json) {
		//console.log("msgHandler", json);
		let msg;
		try {
			msg = JSON.parse(json);
		} catch (e) {
			console.error("Unable to parse SSE message", e);
			return;
		}
		if (msg && 'Key' in msg) {
			switch (msg.Key) {
				case 'error':
					$("#output").show();
					$("#spinner").hide();
					var $job = updateJob(msg);
					$job.find('.status').prepend(document.createTextNode("Error: " + msg.Value.Msg + "\n"));
					break;
				case 'unknown':
					$("#output").show();
					$("#spinner").hide();
					var $job = updateJob(msg);
					$job.find('.status').prepend(document.createTextNode(msg.Value.Msg + "\n"));
					break;
				case 'completed':
					$("#spinner").hide();
					var $job = updateJob(msg);
					$job.remove();
					break;
				case 'info':
					$("#output").show();
					$("#spinner").hide();
					updateJob(msg);
					break;
				case 'link_stream':
					if(!isPlaying()) {
						$("#playa").show();
						updatePlayer(msg.Value.DownloadURL, msg.Value.Title, msg.Value.Artist);
					}
					break;
				case 'recent':
					renderRecent(msg.Value);
					break;
			}
		}
	};

	function renderRecent(items) {
		recentItems = items || [];
		$("#recent_urls").empty();
		if (!items || items.length == 0) {
			$("#recent").hide();
			return;
		}
		$("#recent").show();
		for (let i=0; i< items.length; i++) {
			let artist = items[i].Artist;
			let title = items[i].Title;
			// let description = items[i].Description;
			// if(description.length == 0) description = "n/a";
			let $ru = $("<div>", {class: 'recent_url'});
			let $cont = $("<div>", {class: 'media_meta'});
			$cont.append($("<span>", {class: 'media_artist', text: artist}));
			$cont.append($("<span>", { class: 'media_title', text: title }));
			// let $description = $("<div>", { class: 'media_description', text: description });
			// $cont.append($description);
			$ru.click(function() {
				$(this).closest(".recent_url").toggleClass("selected");
				if( $(".recent_url.selected").length > 0 ) {
					$("#controls").show();
					$("#controls").addClass("fade");
				} else {
					$("#controls").removeClass("fade");
					$("#controls").hide();
				}
				// $description.slideToggle().addClass('overflow_scroll');
			});
			$ru.append($cont);

			let $media = $("<div>", {class: 'media'});
			let $playButton = $("<svg>", {version: "2.0"}).append( $("<use>", {href: "#play-btn"}) );
			let $mediaPlay = $("<div>", {class: 'stream_play', html: $playButton});
			// 'refresh' play button content to allow SVG to display
			$mediaPlay.html($mediaPlay.html());
			$mediaPlay.data("stream_url", items[i].URL);
			$mediaPlay.data("artist", artist);
			$mediaPlay.data("title", title);
			$mediaPlay.click(streamPlayClick);
			$media.append($mediaPlay);
			const progress = getMediaProgress(items[i].URL, title, artist);
			if (progress.duration > 0) {
				const currentTime = new Date(progress.currentTime * 1000).toISOString().slice(11, 19);
				const duration = new Date(progress.duration * 1000).toISOString().slice(11, 19);
				let mediaProgressTxt = currentTime + " / " + duration + " - " + progress.percent.toFixed(0).padStart(3) + "%";
				mediaProgressTxt = mediaProgressTxt.replaceAll(" ", "&nbsp;");
				let $mediaProgress = $("<div>", { class: 'media_progress', html: mediaProgressTxt });
				$media.append($mediaProgress);
			}
			$ru.append($media);
			$("#recent_urls").append($ru);
		}
	}

	function streamPlayClick(e) {
		e.stopPropagation();
		$("#playa").show();
		let url = $(this).data("stream_url");
		let title = $(this).data("title");
		let artist = $(this).data("artist");
		updatePlayer(url, title, artist, true);
	}

	function isPlaying() {
		if(player && !player.audio.paused) {
			return true;
		}
		return false
	}

	function mediaSessionSupported() {
		return 'mediaSession' in navigator;
	}

	function updateMediaSessionMetadata() {
		if (!mediaSessionSupported() || !('MediaMetadata' in window)) {
			return;
		}
		const artworkUrl = new URL('icon.png', document.baseURI).href;
		navigator.mediaSession.metadata = new MediaMetadata({
			title: currentTrack.title || '',
			artist: currentTrack.artist || '',
			album: '2audio',
			artwork: [
				{ src: artworkUrl, sizes: '512x512', type: 'image/png' }
			]
		});
	}

	function updateMediaSessionPlaybackState() {
		if (!mediaSessionSupported() || !player || !player.audio) {
			return;
		}
		navigator.mediaSession.playbackState = player.audio.paused ? 'paused' : 'playing';
	}

	function updateMediaSessionPositionState() {
		if (!mediaSessionSupported() || !('setPositionState' in navigator.mediaSession) || !player || !player.audio) {
			return;
		}
		const audio = player.audio;
		const duration = audio.duration;
		if (!Number.isFinite(duration) || duration <= 0) {
			return;
		}
		const position = Math.min(Math.max(audio.currentTime || 0, 0), duration);
		const playbackRate = audio.playbackRate > 0 ? audio.playbackRate : 1;
		try {
			navigator.mediaSession.setPositionState({
				duration: duration,
				playbackRate: playbackRate,
				position: position
			});
		} catch (e) {
			console.log("MediaSession setPositionState error:", e.message);
		}
	}

	function setMediaSessionActionHandler(action, handler) {
		try {
			navigator.mediaSession.setActionHandler(action, handler);
		} catch (e) {
			console.log('MediaSession action "' + action + '" is not supported');
		}
	}

	function playRecentOffset(offset) {
		if (!recentItems || recentItems.length === 0) {
			return;
		}
		let idx = recentItems.findIndex((item) => item.URL === currentTrack.url);
		if (idx === -1) {
			idx = recentItems.findIndex((item) => item.Title === currentTrack.title && item.Artist === currentTrack.artist);
		}
		if (idx === -1) {
			idx = offset > 0 ? -1 : recentItems.length;
		}
		const nextIdx = idx + offset;
		if (nextIdx < 0 || nextIdx >= recentItems.length) {
			return;
		}
		const item = recentItems[nextIdx];
		$("#playa").show();
		updatePlayer(item.URL, item.Title, item.Artist, true);
	}

	function initMediaSession() {
		if (!mediaSessionSupported() || mediaSessionInitialized) {
			return;
		}
		mediaSessionInitialized = true;

		// Shikwasa installs its own partial Media Session handlers when play() resolves.
		// Take over the session so our metadata, state and handlers aren't overwritten.
		if (typeof player.initMediaSession === 'function') {
			player.initMediaSession = function () {};
		}

		setMediaSessionActionHandler('play', () => { playPlayer(); });
		setMediaSessionActionHandler('pause', () => { player.pause(); });
		setMediaSessionActionHandler('stop', () => {
			player.pause();
			player.seek(0);
		});
		setMediaSessionActionHandler('seekbackward', (details) => {
			const offset = details.seekOffset || 10;
			player.seek(player.currentTime - offset);
			updateMediaSessionPositionState();
		});
		setMediaSessionActionHandler('seekforward', (details) => {
			const offset = details.seekOffset || 10;
			player.seek(player.currentTime + offset);
			updateMediaSessionPositionState();
		});
		setMediaSessionActionHandler('seekto', (details) => {
			if (typeof details.seekTime === 'number') {
				player.seek(details.seekTime);
				updateMediaSessionPositionState();
			}
		});
		setMediaSessionActionHandler('previoustrack', () => { playRecentOffset(-1); });
		setMediaSessionActionHandler('nexttrack', () => { playRecentOffset(1); });

		player.on('play', () => {
			updateMediaSessionMetadata();
			updateMediaSessionPlaybackState();
			updateMediaSessionPositionState();
		});
		player.on('playing', () => {
			updateMediaSessionMetadata();
			updateMediaSessionPlaybackState();
			updateMediaSessionPositionState();
		});
		player.on('pause', () => {
			updateMediaSessionPlaybackState();
			updateMediaSessionPositionState();
		});
		player.on('loadedmetadata', () => {
			updateMediaSessionMetadata();
			updateMediaSessionPositionState();
		});
		player.on('durationchange', updateMediaSessionPositionState);
		player.on('seeked', updateMediaSessionPositionState);
		player.on('ratechange', updateMediaSessionPositionState);
		player.on('ended', () => {
			updateMediaSessionPlaybackState();
			updateMediaSessionPositionState();
		});

		updateMediaSessionMetadata();
	}

	function trackKey(url, title, artist) {
		return "ytdl-" + (url || (title + " - " + artist));
	}

	function getMediaProgress(url, title, artist) {
		let obj = storageGetJSON(trackKey(url, title, artist));
		if (obj && Number.isFinite(obj.currentTime) && Number.isFinite(obj.duration) && obj.duration > 0) {
			let currentTime = Math.min(Math.max(obj.currentTime, 0), obj.duration);
			return {currentTime: currentTime, duration: obj.duration, percent: (currentTime / obj.duration * 100)};
		}
		return {currentTime: 0, duration: 0, percent: 0};
	}

	function playPlayer() {
		try {
			Promise.resolve(player.play()).catch((e) => console.error("play failed", e));
		} catch (e) {
			console.error("play failed", e);
		}
	}

	function updatePlayer(url, title, artist, autoplay=false) {

		trackId = trackKey(url, title, artist);
		currentTrack = { url: url, title: title, artist: artist };
		document.title = "ytdl-" + title + " - " + artist;

		if( player === null ) {
			player = new Shikwasa.Player({
				container: () => document.querySelector('#playa'),
				audio: {
					title: title,
					artist: artist,
					src: url
				},
				speedOptions: [1.0, 1.1, 1.2],
				download: true
			});

			initMediaSession();

			player.on('loadedmetadata', (e) => {
				if (seekTimer !== null) {
					clearInterval(seekTimer);
					seekTimer = null;
				}
				let obj = storageGetJSON(trackId)
				if (obj && obj.currentTime > 0) {
					player.seek(obj.currentTime);
					if (obj.playbackRate) {
						player.playbackRate = obj.playbackRate;
					}
				}

				// store latest play time
				seekTimer = setInterval(() => {
					if (isPlaying()) {
						let o = { currentTime: player.currentTime, duration: player.duration, timestamp: new Date().getTime(), playbackRate: player.playbackRate }
						storageSetJSON(trackId, o);
						updateMediaSessionPositionState();
					}
				}, 2000);
			});

		} else {

			if (seekTimer !== null) {
				clearInterval(seekTimer);
			}

			player.update({
				title: title,
				artist: artist,
				src: url
			});
			updateMediaSessionMetadata();
			updateMediaSessionPlaybackState();
		}

		if(autoplay) {
			playPlayer();
		}

		// Add space for player at bottom of page
		$("body").css("padding-bottom", $(".shk-player").css("height"));
	}

	$('#output').on('click','.status', function() {
		$(this).toggleClass("expand");
	});


	// handle SSE connection/re-connect
	// Credit: https://stackoverflow.com/a/54385402/202311

	function isFunction (functionToCheck) {
		return functionToCheck && {}.toString.call(functionToCheck) === '[object Function]';
	}

	function debounce (func, wait) {
		var timeout;
		var waitFunc;

		return function () {
			if (isFunction(wait)) {
				waitFunc = wait;
			}
			else {
				waitFunc = function () { return wait };
			}

			var context = this, args = arguments;
			var later = function () {
				timeout = null;
				func.apply(context, args);
			};
			clearTimeout(timeout);
			timeout = setTimeout(later, waitFunc());
		};
	}

	var reconnectFunc = debounce(function () {
		setupEventSource();
		// Double every attempt to avoid overwhelming server
		reconnectFrequencySeconds *= 2;
		// Max out at ~1 minute as a compromise between user experience and server load
		if (reconnectFrequencySeconds >= 64) {
			reconnectFrequencySeconds = 64;
		}
	}, function () {
		console.log("evtSource reconnecting in " + reconnectFrequencySeconds + " secs")
		return reconnectFrequencySeconds * 1000;
	});

	async function loadRecent() {
		try {
			const response = await fetch(apiUrl("/recent"));
			if (!response.ok) {
				throw new Error(`Response status: ${response.status}`);
			}
			renderRecent(await response.json());
		} catch (error) {
			console.error(error.message);
		}
	}

	var sseConnectedOnce = false;

	function setupEventSource () {
		evtSource = new EventSource(apiUrl("/sse"));

		evtSource.onopen = function (e) {
			// Reset reconnect frequency upon successful connection
			reconnectFrequencySeconds = 1;
			if (sseConnectedOnce) {
				loadRecent();
			}
			sseConnectedOnce = true;
		};

		evtSource.onerror = function (e) {
			console.log("evtSource error");
			evtSource.close();
			reconnectFunc();
		};

		/*
		evtSource.addEventListener("ping", (event) => {
			//console.log("ping");
			lastPing = new Date();
		});
		*/

		evtSource.onmessage = function (e) {
			let messages = e.data.split(/\r?\n/);
			messages.forEach(msgHandler)
		}
	}

});

// cleanup storage (run once at start)
(function cleanupLocalStorage() {
	let keys = [];
	try {
		for (let i = 0; i < localStorage.length; i++) {
			let name = localStorage.key(i);
			if (name && name.startsWith("ytdl-")) {
				keys.push(name);
			}
		}
	} catch (e) {
		console.warn("Unable to inspect local storage", e);
		return;
	}
	for (let name of keys) {
		let o = storageGetJSON(name);
		if (!o || typeof o.timestamp !== "number") {
			try { localStorage.removeItem(name); } catch (e) { /* ignore */ }
			continue;
		}
		let delta = new Date().getTime() - o.timestamp;
		// remove if older than 7 days
		if (delta > 7 * 86400 * 1000) {
			try { localStorage.removeItem(name); } catch (e) { /* ignore */ }
		}
	}
})();
