// http.h - HTTP requests to the Orbiter server, made with libcurl.

#pragma once

#include <csignal>
#include <map>
#include <string>

#include <curl/curl.h>

namespace magma_client {

struct HttpResponse {
	long status = 0;   // 0: there was no complete answer, see error
	std::string error;
	std::string body;
	std::map<std::string, std::string> headers; // names in lower case
};

class HttpClient {
public:
	// Throws std::invalid_argument unless server is an https address or an
	// http address of this machine. Every request carries the token, and ends
	// early when *stop is set. Of an answer, only max_body bytes are kept.
	HttpClient(const std::string &server, const std::string &token,
			std::size_t max_body, const volatile std::sig_atomic_t *stop);
	~HttpClient();
	HttpClient(const HttpClient &) = delete;
	HttpClient &operator=(const HttpClient &) = delete;

	HttpResponse get(const std::string &path, long timeout_seconds);
	HttpResponse post(const std::string &path, const std::string &body,
			const std::string &content_type, long timeout_seconds);

private:
	std::string server, token;
	std::size_t max_body;
	const volatile std::sig_atomic_t *stop;
	CURL *curl;

	HttpResponse perform(const std::string &path, long timeout_seconds);
};

}
