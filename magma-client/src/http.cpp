// http.cpp - HTTP requests to the Orbiter server, made with libcurl.

#include "http.h"

#include <algorithm>
#include <memory>
#include <stdexcept>

namespace magma_client {

// Plain http would show the token to the network, so it is for tests on this
// machine only.
static void check_server_address(const std::string &server)
{
	std::unique_ptr<CURLU, void (*)(CURLU *)> url(curl_url(), curl_url_cleanup);
	char *scheme = nullptr, *host = nullptr;
	if (curl_url_set(url.get(), CURLUPART_URL, server.c_str(), 0) != CURLUE_OK
			|| curl_url_get(url.get(), CURLUPART_SCHEME, &scheme, 0) != CURLUE_OK
			|| curl_url_get(url.get(), CURLUPART_HOST, &host, 0) != CURLUE_OK) {
		curl_free(scheme);
		throw std::invalid_argument("the server address is not valid");
	}
	const std::string s = scheme, h = host;
	curl_free(scheme);
	curl_free(host);
	const bool is_local = h == "localhost" || h == "127.0.0.1" || h == "[::1]";
	if (s != "https" && !(s == "http" && is_local)) {
		throw std::invalid_argument("the server address must start with https://");
	}
}

// ---------------------------------------------------------------------------
// Callbacks of libcurl
// ---------------------------------------------------------------------------

struct Receiver {
	HttpResponse response;
	std::size_t max_body;
};

static size_t on_body(char *data, size_t, size_t size, void *user)
{
	Receiver *r = static_cast<Receiver *>(user);
	std::string &body = r->response.body;
	body.append(data, std::min(size, r->max_body - body.size()));
	return size;
}

static size_t on_header(char *data, size_t, size_t size, void *user)
{
	Receiver *r = static_cast<Receiver *>(user);
	const std::string line(data, size);
	const std::size_t colon = line.find(':');
	if (colon != std::string::npos) {
		std::string name = line.substr(0, colon);
		for (char &c : name) {
			c = (c >= 'A' && c <= 'Z') ? c + ('a' - 'A') : c;
		}
		const std::size_t first = line.find_first_not_of(" \t", colon + 1);
		const std::size_t last = line.find_last_not_of(" \t\r\n");
		r->response.headers[name] = line.substr(first, last + 1 - first);
	}
	return size;
}

// libcurl calls this at least once per second. Not 0 ends the request.
static int on_progress(void *user, curl_off_t, curl_off_t, curl_off_t, curl_off_t)
{
	return *static_cast<const volatile std::sig_atomic_t *>(user);
}

// ---------------------------------------------------------------------------

HttpClient::HttpClient(const std::string &server, const std::string &token,
		std::size_t max_body, const volatile std::sig_atomic_t *stop)
	: server(server), token(token), max_body(max_body), stop(stop)
{
	check_server_address(server);
	while (this->server.back() == '/') {
		this->server.pop_back();
	}
	curl = curl_easy_init();
	if (curl == nullptr) {
		throw std::runtime_error("cannot initialise libcurl");
	}
}

HttpClient::~HttpClient() { curl_easy_cleanup(curl); }

HttpResponse HttpClient::get(const std::string &path, long timeout_seconds)
{
	curl_easy_reset(curl); // forgets the options, keeps the connection
	return perform(path, timeout_seconds);
}

HttpResponse HttpClient::post(const std::string &path, const std::string &body,
		const std::string &content_type, long timeout_seconds)
{
	curl_easy_reset(curl);
	const std::string type = "Content-Type: " + content_type;
	curl_slist *headers = curl_slist_append(nullptr, type.c_str());
	curl_easy_setopt(curl, CURLOPT_HTTPHEADER, headers);
	curl_easy_setopt(curl, CURLOPT_POSTFIELDS, body.data());
	curl_easy_setopt(curl, CURLOPT_POSTFIELDSIZE_LARGE, curl_off_t(body.size()));
	const HttpResponse response = perform(path, timeout_seconds);
	curl_slist_free_all(headers);
	return response;
}

HttpResponse HttpClient::perform(const std::string &path, long timeout_seconds)
{
	Receiver receiver = { HttpResponse(), max_body };
	char error[CURL_ERROR_SIZE] = "";

	// The other defaults of libcurl are what we want: it checks certificates
	// and does not follow redirects, so the token goes to our server only.
	curl_easy_setopt(curl, CURLOPT_URL, (server + path).c_str());
	curl_easy_setopt(curl, CURLOPT_HTTPAUTH, CURLAUTH_BEARER);
	curl_easy_setopt(curl, CURLOPT_XOAUTH2_BEARER, token.c_str());
	curl_easy_setopt(curl, CURLOPT_USERAGENT, "orbiter-magma-client/1");
	curl_easy_setopt(curl, CURLOPT_ERRORBUFFER, error);
	curl_easy_setopt(curl, CURLOPT_NOSIGNAL, 1L);
	curl_easy_setopt(curl, CURLOPT_CONNECTTIMEOUT, 10L);
	curl_easy_setopt(curl, CURLOPT_TIMEOUT, timeout_seconds);
	curl_easy_setopt(curl, CURLOPT_WRITEFUNCTION, on_body);
	curl_easy_setopt(curl, CURLOPT_WRITEDATA, &receiver);
	curl_easy_setopt(curl, CURLOPT_HEADERFUNCTION, on_header);
	curl_easy_setopt(curl, CURLOPT_HEADERDATA, &receiver);
	curl_easy_setopt(curl, CURLOPT_NOPROGRESS, 0L);
	curl_easy_setopt(curl, CURLOPT_XFERINFOFUNCTION, on_progress);
	curl_easy_setopt(curl, CURLOPT_XFERINFODATA, stop);
	if (server.compare(0, 5, "http:") == 0) {
		curl_easy_setopt(curl, CURLOPT_NOPROXY, "*"); // stay on this machine
	}

	const CURLcode code = curl_easy_perform(curl);
	HttpResponse &response = receiver.response;
	if (code == CURLE_OK) {
		curl_easy_getinfo(curl, CURLINFO_RESPONSE_CODE, &response.status);
	}
	else {
		response.error = error[0] ? error : curl_easy_strerror(code);
	}
	return response;
}

}
