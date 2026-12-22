// Original procedural renderer. No external models or personal likeness.
#include <cuda_runtime.h>
#include <cstdio>
#include <cmath>
#include <cstdint>
#include <cstring>
#ifdef _WIN32
#include <fcntl.h>
#include <io.h>
#endif

constexpr int W=320, H=180, N=1600;
struct Palette { uint32_t colors[11]; };
__device__ float ellipse(float x,float y,float cx,float cy,float rx,float ry) {
    x=(x-cx)/rx; y=(y-cy)/ry; return x*x+y*y;
}
// Compute an RMS envelope plus sign transitions from the paired actual output samples.
__global__ void features(const int16_t* pcm, float* f) {
    __shared__ float sums[128]; __shared__ unsigned edges[128];
    int t=threadIdx.x; float e=0; unsigned z=0;
    for (int i=t;i<N;i+=128) {
        float s=pcm[i]/32768.f; e+=s*s;
        if(i && ((pcm[i]<0)!=(pcm[i-1]<0))) ++z;
    }
    sums[t]=e; edges[t]=z; __syncthreads();
    for(int d=64;d;d/=2) { if(t<d) { sums[t]+=sums[t+d]; edges[t]+=edges[t+d]; } __syncthreads(); }
    if(!t) { f[0]=fminf(1.f,sqrtf(sums[0]/N)*5.5f); f[1]=fminf(1.f,edges[0]/140.f); }
}
__global__ void render(unsigned char* dst,const float* f,Palette p,unsigned frame) {
    int i=blockIdx.x*blockDim.x+threadIdx.x; if(i>=W*H)return;
    float x=i%W,y=i/W;
    const float e=f[0], tone=f[1];
    float bx=x-(1.7f*sinf(frame*.12f)), by=y-(.7f*cosf(frame*.16f)-e);
    const uint32_t *c=p.colors; uint32_t v=c[0];
    if(x>=18&&x<302&&y>=12&&y<168) v=c[1];
    if(ellipse(x,y,160,89,89,72)<1) v=c[2];
    if(ellipse(x,y,160,89,85,68)<1) v=c[1];
    if(ellipse(x,y,160,193,64,56)<1 && y<168) v=c[3];
    if(ellipse(bx,by,160,119,15,29)<1) v=c[5];
    if(ellipse(bx,by,160,78,45,53)<1) v=c[6];
    if(ellipse(bx,by,116,85,7,12)<1||ellipse(bx,by,204,85,7,12)<1) v=c[5];
    if(ellipse(bx,by,160,83,38,44)<1) v=c[4];
    if(ellipse(bx,by,145,48,30,17)<1 || ellipse(bx,by,168,45,27,12)<1 || ellipse(bx,by,123,67,6,19)<1) v=c[6];
    if(ellipse(bx,by,144,74,9,1.9f)<1||ellipse(bx,by,177,74,9,1.9f)<1) v=c[6];
    float blink=(frame%43==39)?1.f:4.1f;
    if(ellipse(bx,by,144,84,7.5f,blink)<1||ellipse(bx,by,176,84,7.5f,blink)<1) v=c[10];
    if(ellipse(bx,by,145,84,2.9f,blink)<1||ellipse(bx,by,177,84,2.9f,blink)<1) v=c[7];
    if(ellipse(bx,by,160,96,3.4f,1.5f)<1) v=c[5];
    float mx=12.f-e*4.4f+tone*2.1f,my=1.2f+e*10.f;
    if(ellipse(bx,by,160,112,mx,my+1.9f)<1) v=c[8];
    if(ellipse(bx,by,160,112,mx-1.5f,my)<1) v=c[9];
    if(e>.25f && by<112-my*.35f && ellipse(bx,by,160,112,mx-2.1f,my-1.1f)<1) v=c[10];
    if(x>35&&x<67&&y>130&&y<137) v=c[0];
    if(x>35&&x<36+30*e&&y>130&&y<137) v=c[8];
    dst[3*i]=v>>16; dst[3*i+1]=v>>8; dst[3*i+2]=v;
}
#define TRY(op) do { if(cudaError_t err=(op)) { std::fprintf(stderr,"GPU failure (%s): %s\n",#op,cudaGetErrorName(err)); return 2; } } while(0)
int main(int argc, char** argv) {
    const bool session = argc == 2 && std::strcmp(argv[1], "--node-session") == 0;
    if (argc != 1 && !session) return 3;
#ifdef _WIN32
    _setmode(_fileno(stdin), _O_BINARY); _setmode(_fileno(stdout), _O_BINARY);
#endif
    Palette palette{};
    if(std::fread(&palette,1,sizeof(palette),stdin)!=sizeof(palette)) return 3;
    for(auto c:palette.colors) if(c>0xffffff) return 3;
    TRY(cudaSetDevice(0));
    cudaDeviceProp prop{}; TRY(cudaGetDeviceProperties(&prop,0));
    float *devFeat=nullptr; int16_t *devPCM=nullptr; unsigned char *devRGB=nullptr;
    TRY(cudaMalloc(&devFeat,2*sizeof(float))); TRY(cudaMalloc(&devPCM,N*sizeof(int16_t))); TRY(cudaMalloc(&devRGB,W*H*3));
    std::fprintf(stderr,"CUDA renderer ready: %s CC %d.%d\n",prop.name,prop.major,prop.minor); std::fflush(stderr);
    if(std::fputc('R',stdout)==EOF||std::fflush(stdout)) return 4;
    int16_t host[N]; unsigned char rgb[W*H*3]; unsigned n=0;
    while(true) {
        size_t sz=std::fread(host,1,sizeof(host),stdin); if(!sz&&std::feof(stdin)) break;
        if(sz!=sizeof(host)||(!session && n>=300)) return 3;
        TRY(cudaMemcpy(devPCM,host,sizeof(host),cudaMemcpyHostToDevice));
        features<<<1,128>>>(devPCM,devFeat); TRY(cudaGetLastError());
        render<<<(W*H+127)/128,128>>>(devRGB,devFeat,palette,n++); TRY(cudaGetLastError());
        TRY(cudaMemcpy(rgb,devRGB,sizeof(rgb),cudaMemcpyDeviceToHost));
        if(std::fwrite(rgb,1,sizeof(rgb),stdout)!=sizeof(rgb)||std::fflush(stdout)) return 4;
    }
    TRY(cudaFree(devPCM)); TRY(cudaFree(devFeat)); TRY(cudaFree(devRGB)); TRY(cudaDeviceReset());
    std::fprintf(stderr,"CUDA context released; frames=%u\n",n);
    return 0;
}
