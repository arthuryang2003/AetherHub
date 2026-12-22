// Fixed operator-only smoke job. No stdin, external files, dynamic work, or CPU fallback.
#include <cuda_runtime.h>

#include <cstdint>
#include <cstdio>
#include <cstdlib>

namespace {
constexpr int kSide = 2;
constexpr int kElements = kSide * kSide;
constexpr int kBytes = kElements * sizeof(std::int32_t);

__global__ void matrix_product(const std::int32_t* left, const std::int32_t* right,
                               std::int32_t* out) {
    const unsigned index = threadIdx.x;
    if (index >= kElements) return;
    const unsigned row = index / kSide;
    const unsigned col = index % kSide;
    std::int32_t value = 0;
    for (unsigned i = 0; i < kSide; ++i) {
        value += left[row * kSide + i] * right[i * kSide + col];
    }
    out[index] = value;
}

bool checked(cudaError_t rc, const char* operation) {
    if (rc == cudaSuccess) return true;
    std::fprintf(stderr, "cuda_matrix_verify: %s: %s\n", operation, cudaGetErrorName(rc));
    return false;
}

bool on_selected_device(const void* ptr) {
    cudaPointerAttributes attr{};
    return checked(cudaPointerGetAttributes(&attr, ptr), "pointer_attributes") &&
           attr.type == cudaMemoryTypeDevice && attr.device == 0;
}

void json_ascii(const char* s) {
    std::putchar('"');
    for (; *s != '\0'; ++s) {
        const unsigned char c = static_cast<unsigned char>(*s);
        if (c == '"' || c == '\\') std::putchar('\\');
        std::putchar(c < 0x20 || c > 0x7e ? '?' : c);
    }
    std::putchar('"');
}

struct DeviceJob {
    std::int32_t* a = nullptr;
    std::int32_t* b = nullptr;
    std::int32_t* c = nullptr;
    cudaEvent_t before = nullptr;
    cudaEvent_t after = nullptr;
    bool opened = true;

    bool release() {
        if (!opened) return true;
        opened = false;
        bool ok = true;
        if (after && !checked(cudaEventDestroy(after), "destroy_end")) ok = false;
        if (before && !checked(cudaEventDestroy(before), "destroy_start")) ok = false;
        if (c && !checked(cudaFree(c), "free_output")) ok = false;
        if (b && !checked(cudaFree(b), "free_right")) ok = false;
        if (a && !checked(cudaFree(a), "free_left")) ok = false;
        if (!checked(cudaDeviceReset(), "reset_context")) ok = false;
        return ok;
    }
    ~DeviceJob() { release(); }
};
} // namespace

int main(int argc, char**) {
    if (argc != 1) {
        std::fputs("cuda_matrix_verify: this program accepts no options\n", stderr);
        return EXIT_FAILURE;
    }
    int devices = 0;
    if (!checked(cudaGetDeviceCount(&devices), "device_count") || devices != 1) {
        std::fputs("cuda_matrix_verify: expected exactly one runtime-visible CUDA device\n", stderr);
        return EXIT_FAILURE;
    }
    if (!checked(cudaSetDevice(0), "set_device")) return EXIT_FAILURE;
    DeviceJob job;
    cudaDeviceProp properties{};
    int driver_version = 0;
    int runtime_version = 0;
    if (!checked(cudaGetDeviceProperties(&properties, 0), "device_properties") ||
        !checked(cudaDriverGetVersion(&driver_version), "driver_version") ||
        !checked(cudaRuntimeGetVersion(&runtime_version), "runtime_version") ||
        driver_version <= 0 || runtime_version <= 0) return EXIT_FAILURE;

    constexpr std::int32_t left[kElements] = {1, 2, 3, 4};
    constexpr std::int32_t right[kElements] = {5, 6, 7, 8};
    constexpr std::int32_t expected[kElements] = {19, 22, 43, 50};
    std::int32_t output[kElements] = {};
    if (!checked(cudaMalloc(reinterpret_cast<void**>(&job.a), kBytes), "allocate_left") ||
        !checked(cudaMalloc(reinterpret_cast<void**>(&job.b), kBytes), "allocate_right") ||
        !checked(cudaMalloc(reinterpret_cast<void**>(&job.c), kBytes), "allocate_output") ||
        !on_selected_device(job.a) || !on_selected_device(job.b) || !on_selected_device(job.c) ||
        !checked(cudaMemcpy(job.a, left, kBytes, cudaMemcpyHostToDevice), "upload_left") ||
        !checked(cudaMemcpy(job.b, right, kBytes, cudaMemcpyHostToDevice), "upload_right") ||
        !checked(cudaMemset(job.c, 0, kBytes), "initialize_output") ||
        !checked(cudaEventCreate(&job.before), "create_start") ||
        !checked(cudaEventCreate(&job.after), "create_end") ||
        !checked(cudaEventRecord(job.before), "record_start")) return EXIT_FAILURE;

    matrix_product<<<1, kElements>>>(job.a, job.b, job.c);
    if (!checked(cudaGetLastError(), "launch_kernel") ||
        !checked(cudaEventRecord(job.after), "record_end") ||
        !checked(cudaEventSynchronize(job.after), "sync_kernel") ||
        !checked(cudaMemcpy(output, job.c, kBytes, cudaMemcpyDeviceToHost), "download_output")) return EXIT_FAILURE;
    float elapsed_ms = -1;
    if (!checked(cudaEventElapsedTime(&elapsed_ms, job.before, job.after), "kernel_elapsed") ||
        !(elapsed_ms >= 0.0f && elapsed_ms <= 60000.0f)) return EXIT_FAILURE;
    for (int i = 0; i < kElements; ++i) {
        if (output[i] != expected[i]) {
            std::fputs("cuda_matrix_verify: unexpected device result\n", stderr);
            return EXIT_FAILURE;
        }
    }
    if (!job.release()) return EXIT_FAILURE;
    std::printf("{\"schema\":\"aether.cuda.matrix.verify.v1\",\"backend\":\"cuda\",\"device_count\":1,\"device_index\":0,\"device_name\":");
    json_ascii(properties.name);
    std::printf(",\"device_uuid_hex\":\"");
    for (unsigned i = 0; i < sizeof(properties.uuid.bytes); ++i) {
        std::printf("%02x", static_cast<unsigned>(static_cast<unsigned char>(properties.uuid.bytes[i])));
    }
    std::printf("\",\"compute_capability\":[%d,%d],\"driver_version\":%d,\"runtime_version\":%d,"
                "\"gpu_elapsed_ms\":%.6f,\"input_left\":[[1,2],[3,4]],\"input_right\":[[5,6],[7,8]],"
                "\"output\":[[%d,%d],[%d,%d]],\"context_released\":true}\n",
                properties.major, properties.minor, driver_version, runtime_version, elapsed_ms,
                static_cast<int>(output[0]), static_cast<int>(output[1]), static_cast<int>(output[2]), static_cast<int>(output[3]));
    return std::fflush(stdout) == 0 ? EXIT_SUCCESS : EXIT_FAILURE;
}
