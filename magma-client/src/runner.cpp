// runner.cpp - checks one Magma program and runs it in a child process.

#include "runner.h"
#include "check.h"

#include <cctype>
#include <cerrno>
#include <chrono>
#include <csignal>
#include <cstdlib>
#include <cstring>
#include <filesystem>
#include <fstream>
#include <iterator>
#include <stdexcept>
#include <vector>

#include <fcntl.h>
#include <poll.h>
#include <sys/resource.h>
#include <sys/wait.h>
#include <unistd.h>

namespace magma_client {

namespace fs = std::filesystem;
using Clock = std::chrono::steady_clock;

static const std::size_t max_result_size = 32 * 1024 * 1024;
static const std::size_t max_log_size = 64 * 1024;
static const std::size_t max_message_size = 8 * 1024 - 200; // and a heading

// Magma prints these before and after the program. What comes before the
// first one (about the licence, for instance) stays on this machine. The
// second one proves that the program ran to its end: a result that was cut
// off by an error must not be taken for a complete one.
static const std::string begin_mark = "orbiter-magma-client: begin";
static const std::string end_mark = "orbiter-magma-client: end";

static std::runtime_error system_error(const std::string &what)
{
	return std::runtime_error(what + ": " + std::strerror(errno));
}

// A private directory, removed with the object.
class TemporaryDirectory {
public:
	fs::path path;

	TemporaryDirectory()
	{
		std::string name = fs::temp_directory_path() / "orbiter-magma-XXXXXX";
		if (mkdtemp(&name[0]) == nullptr) { // creates it with mode 0700
			throw system_error("cannot create a temporary directory");
		}
		path = name;
	}
	~TemporaryDirectory()
	{
		std::error_code ignored;
		fs::remove_all(path, ignored);
	}
	TemporaryDirectory(const TemporaryDirectory &) = delete;
	TemporaryDirectory &operator=(const TemporaryDirectory &) = delete;
};

// A child process in its own process group, killed with the object.
class Process {
public:
	Process(const std::vector<std::string> &command, const fs::path &directory)
	{
		std::vector<char *> argv;
		for (const std::string &word : command) {
			argv.push_back(const_cast<char *>(word.c_str()));
		}
		argv.push_back(nullptr);

		int fd[2];
		if (pipe(fd) != 0) {
			throw system_error("cannot create a pipe");
		}
		pid = fork();
		if (pid == 0) {
			run_child(argv.data(), directory.c_str(), fd[1]);
		}
		close(fd[1]);
		output = fd[0];
		if (pid < 0) {
			close(output);
			throw system_error("cannot create a process");
		}
		setpgid(pid, pid); // the child does the same, whoever comes first
		fcntl(output, F_SETFL, O_NONBLOCK);
	}
	~Process()
	{
		kill(-pid, SIGKILL); // the whole group, also after Magma has ended
		if (is_running) {
			waitpid(pid, nullptr, 0);
		}
		close(output);
	}
	Process(const Process &) = delete;
	Process &operator=(const Process &) = delete;

	bool has_ended()
	{
		if (is_running && waitpid(pid, nullptr, WNOHANG) == pid) {
			is_running = false;
		}
		return !is_running;
	}

	// Waits up to 0.2 s for output, then returns what is there.
	std::string read_output()
	{
		std::string text(max_log_size, '\0');
		pollfd p = { is_open ? output : -1, POLLIN, 0 };
		poll(&p, 1, 200);
		const ssize_t n = is_open ? read(output, &text[0], text.size()) : 0;
		is_open = is_open && n != 0; // 0 is the end, -1 is nothing yet
		text.resize(n > 0 ? n : 0);
		return text;
	}

private:
	pid_t pid;
	int output;
	bool is_open = true;
	bool is_running = true;

	// Between fork and exec: system calls only.
	[[noreturn]] static void run_child(char **argv, const char *directory,
			int output)
	{
		setpgid(0, 0);
		signal(SIGPIPE, SIG_DFL);
		dup2(open("/dev/null", O_RDONLY), 0);
		dup2(output, 1);
		dup2(output, 2);
		for (int fd = 3; fd < 256; fd++) {
			close(fd); // the connection to the server, for instance
		}
		// Stops a program that would fill the disk.
		const rlimit file_size = { max_result_size + 1, max_result_size + 1 };
		if (chdir(directory) == 0 && setrlimit(RLIMIT_FSIZE, &file_size) == 0) {
			execvp(argv[0], argv);
		}
		_exit(127);
	}
};

// The end of Magma's output, fit to be shown to the user of the job: plain
// text without absolute paths.
static std::string clean_message(const std::string &text)
{
	std::string clean;
	for (std::size_t i = 0; i < text.size(); i++) {
		if (text[i] == '/' && (i == 0 || !std::isalnum(
				static_cast<unsigned char>(text[i - 1])))) {
			clean += "<path>";
			i = text.find_first_of(" \n\"'`,;:()<>", i);
			if (i == std::string::npos) {
				break;
			}
		}
		const char c = text[i];
		clean += (c >= ' ' && c <= '~') || c == '\n' ? c : ' ';
	}
	if (clean.size() > max_message_size) {
		clean.erase(0, clean.size() - max_message_size);
		clean.erase(0, clean.find('\n') + 1); // begin with a whole line
	}
	return clean;
}

RunResult run_magma(const MagmaOptions &options, const std::string &code,
		long time_limit_seconds, const std::function<bool()> &keep_going)
{
	std::string output_file;
	try {
		output_file = check_magma_code(code);
	}
	catch (const CheckError &e) {
		return { RunResult::failure, "The computer that runs Magma refused "
				"the program: " + std::string(e.what()) };
	}

	// The first line of the program is not moved, so that the line numbers in
	// Magma's messages are right.
	TemporaryDirectory directory;
	std::ofstream program(directory.path / program_file_name, std::ios::binary);
	program << "SetQuitOnError(true); printf \"" << begin_mark << "\\n\"; "
			<< code << "\nprintf \"" << end_mark << "\\n\";\nquit;\n";
	program.close();
	if (!program) {
		throw std::runtime_error("cannot write the program to the disk");
	}

	const auto end_time = Clock::now() + std::chrono::seconds(time_limit_seconds);
	std::string log;
	bool has_begun = false;
	{
		Process magma({ options.magma, "-b", "-n", "-S", "1", "-l",
				std::to_string(options.memory_mb * 1024 * 1024),
				program_file_name }, directory.path);
		for (bool has_ended = false; !has_ended; ) {
			has_ended = magma.has_ended(); // before reading, to miss nothing
			log += magma.read_output();
			const std::size_t begin = has_begun
					? std::string::npos : log.find(begin_mark);
			if (begin != std::string::npos) {
				has_begun = true;
				log.erase(0, begin + begin_mark.size());
			}
			if (log.size() > max_log_size) {
				log.erase(0, log.size() - max_log_size);
			}
			if (!has_ended && Clock::now() >= end_time) {
				return { RunResult::failure, "Magma was stopped at the time "
						"limit of " + std::to_string(time_limit_seconds)
						+ " seconds." };
			}
			if (!has_ended && !keep_going()) {
				return { RunResult::stopped, "" };
			}
		}
	}
	if (!has_begun) {
		throw std::runtime_error("cannot start " + options.magma + " " + log);
	}

	std::ifstream file(directory.path / output_file, std::ios::binary);
	const std::string result(std::istreambuf_iterator<char>(file), {});
	if (result.size() > max_result_size) {
		return { RunResult::failure, "The result is larger than 32 MiB." };
	}
	if (log.find(end_mark) == std::string::npos) {
		return { RunResult::failure, "Magma stopped before the end of the "
				"program. Its last messages:\n" + clean_message(log) };
	}
	if (result.empty()) {
		return { RunResult::failure, "Magma wrote no result. Its last "
				"messages:\n" + clean_message(log) };
	}
	return { RunResult::success, result };
}

}
