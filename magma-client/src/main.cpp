// main.cpp - the options and the main loop of orbiter-magma-client.
//
// The client asks the Orbiter server for a Magma program, checks it, runs it
// and sends back the file that it wrote. Then it asks for the next one.

#include "check.h"
#include "http.h"
#include "runner.h"

#include <algorithm>
#include <chrono>
#include <csignal>
#include <ctime>
#include <filesystem>
#include <fstream>
#include <iostream>
#include <iterator>
#include <random>
#include <stdexcept>
#include <thread>

#include <sys/stat.h>

using namespace magma_client;
using Clock = std::chrono::steady_clock;

// Exit codes. Starting again does not help after exit_setup.
enum { exit_ok = 0, exit_failure = 1, exit_setup = 2 };

static const char usage[] =
	"usage: orbiter-magma-client --server <https address> --token-file <file>\n"
	"       orbiter-magma-client --run <file.magma>\n"
	"       orbiter-magma-client --check <file.magma>\n"
	"\n"
	"The first form serves an Orbiter server until it is stopped.\n"
	"--run checks a file, runs it in Magma and prints the result.\n"
	"--check checks a file and does nothing else.\n"
	"\n"
	"--magma <path>        the Magma program (default: magma, found in PATH)\n"
	"--memory-mb <number>  the memory limit for Magma (default: 2000)\n";

static volatile std::sig_atomic_t stop_requested = 0;

static void on_signal(int) { stop_requested = 1; }

// Writes one line. The message may hold text from outside.
static void log_line(std::string message)
{
	std::replace_if(message.begin(), message.end(),
			[](unsigned char c) { return c < ' ' || c == 127; }, ' ');
	char now[32];
	const std::time_t t = std::time(nullptr);
	std::strftime(now, sizeof now, "%Y-%m-%d %H:%M:%S", std::localtime(&t));
	std::cerr << now << "  " << message << std::endl;
}

static long parse_number(const std::string &s, long max)
{
	if (s.empty() || s.size() > 18
			|| s.find_first_not_of("0123456789") != std::string::npos
			|| std::stol(s) < 1 || std::stol(s) > max) {
		throw std::invalid_argument("'" + s + "' is not a number from 1 to "
				+ std::to_string(max));
	}
	return std::stol(s);
}

static std::string read_file(const std::string &name)
{
	std::ifstream file(name, std::ios::binary);
	if (!file) {
		throw std::invalid_argument("cannot read " + name);
	}
	return std::string(std::istreambuf_iterator<char>(file), {});
}

static std::string read_token(const std::string &file_name)
{
	std::string token = read_file(file_name);
	token.erase(token.find_last_not_of(" \t\r\n") + 1);
	if (token.empty() || !std::all_of(token.begin(), token.end(),
			[](char c) { return c > ' ' && c <= '~'; })) {
		throw std::invalid_argument(file_name
				+ " must hold the token and nothing else");
	}
	struct stat info;
	if (stat(file_name.c_str(), &info) == 0 && (info.st_mode & 077) != 0) {
		log_line("warning: others can read the token, use: chmod 600 "
				+ file_name);
	}
	return token;
}

// Waits after a failure: 1, 2, 4, ... 60 seconds, changed by up to a fifth at
// random, so that many clients do not come back at the same moment.
static void back_off(int nb_failures)
{
	static std::mt19937 random{ std::random_device{}() };
	const double seconds = std::min(60.0, (1 << std::min(nb_failures - 1, 6))
			* std::uniform_real_distribution<>(0.8, 1.2)(random));
	const auto end = Clock::now() + std::chrono::duration<double>(seconds);
	while (!stop_requested && Clock::now() < end) {
		std::this_thread::sleep_for(std::chrono::milliseconds(100));
	}
}

static std::string describe(const HttpResponse &response)
{
	return response.status == 0 ? response.error
			: "the server answered " + std::to_string(response.status);
}

// Sends a "result" or an "error". The work may have taken hours, so this
// tries for about two minutes if the server has trouble.
static void send(HttpClient &http, const std::string &task,
		const std::string &kind, const std::string &body)
{
	const std::string type = kind == "result"
			? "application/octet-stream" : "text/plain; charset=utf-8";
	for (int attempt = 1; !stop_requested; attempt++) {
		const HttpResponse response = http.post(
				"/magma/v1/task/" + task + "/" + kind, body, type, 600);
		if (response.status == 200) {
			log_line("task " + task + ": " + kind + " sent, "
					+ std::to_string(body.size()) + " bytes");
			return;
		}
		log_line("task " + task + ": " + kind + " not sent, "
				+ describe(response));
		const bool may_retry = response.status == 0 || response.status >= 500;
		if (!may_retry || attempt == 8) {
			return;
		}
		back_off(attempt);
	}
}

static void handle_task(HttpClient &http, const MagmaOptions &magma,
		const std::string &task, long time_limit, const std::string &code)
{
	log_line("task " + task + ": received, " + std::to_string(code.size())
			+ " bytes, time limit " + std::to_string(time_limit) + " s");

	const auto interval = std::chrono::seconds(15);
	auto next_keep_alive = Clock::now() + interval;
	bool is_cancelled = false;
	auto keep_going = [&]() {
		if (!stop_requested && Clock::now() >= next_keep_alive) {
			// Only 410 matters: Magma goes on while the server is away.
			is_cancelled = http.get("/magma/v1/task/" + task, 10).status == 410;
			next_keep_alive = Clock::now() + interval;
		}
		return !stop_requested && !is_cancelled;
	};

	RunResult result;
	try {
		result = run_magma(magma, code, time_limit, keep_going);
	}
	catch (const std::runtime_error &e) {
		log_line("task " + task + ": " + e.what()); // may name local files
		result = { RunResult::failure,
				"Magma could not be started on the computer that runs it." };
	}
	if (result.status == RunResult::success) {
		send(http, task, "result", result.text);
	}
	else if (result.status == RunResult::failure) {
		log_line("task " + task + ": " + result.text);
		send(http, task, "error", result.text);
	}
	else {
		log_line("task " + task + (is_cancelled
				? ": cancelled by the server" : ": stopped with the client"));
	}
}

static int serve(const std::string &server, const std::string &token_file,
		const MagmaOptions &magma)
{
	// One byte more than allowed, so that the check sees the excess.
	HttpClient http(server, read_token(token_file), max_code_size + 1,
			&stop_requested);
	log_line("asking " + server + " for work");

	int nb_failures = 0;
	while (!stop_requested) {
		// The server answers within 50 seconds, with or without work.
		HttpResponse response = http.get("/magma/v1/task", 70);
		if (stop_requested) {
			break;
		}
		if (response.status == 204) {
			nb_failures = 0;
			continue;
		}
		if (response.status == 401) {
			log_line("the server does not accept the token in " + token_file);
			return exit_setup;
		}
		std::string problem = describe(response);
		if (response.status == 200) {
			const std::string task = response.headers["x-task-id"];
			long time_limit = 0;
			try {
				parse_number(task, 999999999999999999);
				time_limit = parse_number(response.headers["x-time-limit"],
						30 * 24 * 3600);
			}
			catch (const std::invalid_argument &e) {
				problem = "wrong task header, " + std::string(e.what());
			}
			if (time_limit > 0) {
				nb_failures = 0;
				handle_task(http, magma, task, time_limit, response.body);
				continue;
			}
		}
		log_line(problem + ", trying again");
		back_off(++nb_failures);
	}
	log_line("stopped");
	return exit_ok;
}

static int check_file(const std::string &name)
{
	try {
		std::cout << name << ": accepted, writes "
				<< check_magma_code(read_file(name)) << std::endl;
		return exit_ok;
	}
	catch (const CheckError &e) {
		std::cout << name << ": refused, " << e.what() << std::endl;
		return exit_failure;
	}
}

static int run_file(const std::string &name, const MagmaOptions &magma)
{
	const RunResult result = run_magma(magma, read_file(name), 3600,
			[]() { return !stop_requested; });
	if (result.status == RunResult::success) {
		std::cout << result.text << std::flush;
		return exit_ok;
	}
	std::cerr << (result.status == RunResult::stopped
			? "stopped" : result.text) << std::endl;
	return exit_failure;
}

static int run(int argc, char **argv)
{
	std::string server, token_file, file_to_run, file_to_check;
	MagmaOptions magma;

	for (int i = 1; i < argc; i += 2) {
		const std::string name = argv[i];
		const std::string value = i + 1 < argc ? argv[i + 1] : "";
		if (value.empty()) {
			throw std::invalid_argument(name + " needs a value");
		}
		else if (name == "--server") { server = value; }
		else if (name == "--token-file") { token_file = value; }
		else if (name == "--run") { file_to_run = value; }
		else if (name == "--check") { file_to_check = value; }
		else if (name == "--magma") { magma.magma = value; }
		else if (name == "--memory-mb") {
			magma.memory_mb = parse_number(value, 100000000);
		}
		else {
			throw std::invalid_argument("unknown option " + name);
		}
	}
	// Magma is started in another directory, so make a relative path absolute.
	if (magma.magma.find('/') != std::string::npos) {
		magma.magma = std::filesystem::absolute(magma.magma).string();
	}
	if (!file_to_check.empty()) {
		return check_file(file_to_check);
	}
	if (!file_to_run.empty()) {
		return run_file(file_to_run, magma);
	}
	if (server.empty() || token_file.empty()) {
		throw std::invalid_argument("--server and --token-file are needed");
	}
	return serve(server, token_file, magma);
}

int main(int argc, char **argv)
{
	struct sigaction action = {};
	action.sa_handler = on_signal;
	sigaction(SIGINT, &action, nullptr);
	sigaction(SIGTERM, &action, nullptr);
	std::signal(SIGPIPE, SIG_IGN); // a closed connection is an error, no more

	try {
		return run(argc, argv);
	}
	catch (const std::invalid_argument &e) {
		std::cerr << "orbiter-magma-client: " << e.what() << "\n\n" << usage;
		return exit_setup;
	}
	catch (const std::exception &e) {
		std::cerr << "orbiter-magma-client: " << e.what() << std::endl;
		return exit_failure;
	}
}
