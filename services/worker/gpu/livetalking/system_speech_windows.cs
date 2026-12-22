// AetherHub's local-only adapter. Uses the workstation's Windows/.NET API;
// no Microsoft executable, assembly, engine or voice data is in this program.
using System;
using System.IO;
using System.Speech.AudioFormat;
using System.Speech.Synthesis;
using System.Text;

internal static class SystemSpeechVoice
{
    private const int Rate = 16000;
    private const int MaxInput = 600;
    private const int MaxPcm = Rate * 2 * 12;
    // Only the tested Microsoft desktop SAPI voice. An arbitrary installed
    // provider, a OneCore registry alias, or a cloud voice is not a fallback.
    private const string VoiceName = "Microsoft Huihui Desktop";
    private const string VoiceId = "TTS_MS_ZH-CN_HUIHUI_11.0";
    private static readonly UTF8Encoding Utf8 = new UTF8Encoding(false, true);

    private sealed class CappedAudio : MemoryStream
    {
        public override void Write(byte[] bytes, int offset, int count)
        {
            if (count < 0 || Position > MaxPcm - count)
                throw new IOException("Speech audio limit exceeded.");
            base.Write(bytes, offset, count);
        }
        public override void WriteByte(byte value)
        {
            if (Position >= MaxPcm)
                throw new IOException("Speech audio limit exceeded.");
            base.WriteByte(value);
        }
        public override void SetLength(long length)
        {
            if (length < 0 || length > MaxPcm)
                throw new IOException("Speech audio limit exceeded.");
            base.SetLength(length);
        }
    }

    private static string ReadPlainText()
    {
        var input = Console.OpenStandardInput();
        byte[] data = new byte[MaxInput + 1];
        int used = 0;
        while (used < data.Length)
        {
            int read = input.Read(data, used, data.Length - used);
            if (read == 0) break;
            used += read;
        }
        if (used == 0 || used > MaxInput) throw new ArgumentException();
        string text = Utf8.GetString(data, 0, used);
        if (String.IsNullOrWhiteSpace(text)) throw new ArgumentException();
        int count = 0;
        for (int i = 0; i < text.Length; i++)
        {
            if (Char.IsControl(text[i]) || ++count > 120) throw new ArgumentException();
            if (Char.IsHighSurrogate(text[i])) i++; // strict decoder checked the pair
        }
        return text;
    }

    private static bool Supported(VoiceInfo info)
    {
        string vendor;
        return String.Equals(info.Id, VoiceId, StringComparison.OrdinalIgnoreCase)
            && String.Equals(info.Name, VoiceName, StringComparison.Ordinal)
            && String.Equals(info.Culture.Name, "zh-CN", StringComparison.OrdinalIgnoreCase)
            && info.AdditionalInfo.TryGetValue("Vendor", out vendor)
            && String.Equals(vendor, "Microsoft", StringComparison.OrdinalIgnoreCase);
    }

    private static bool SelectInstalledVoice(SpeechSynthesizer synth)
    {
        int count = 0;
        foreach (var candidate in synth.GetInstalledVoices())
        {
            if (candidate.Enabled && Supported(candidate.VoiceInfo)) count++;
        }
        if (count != 1) return false;
        synth.SelectVoice(VoiceName);
        return Supported(synth.Voice);
    }

    private static void WriteWave(Stream pcm)
    {
        int size = checked((int)pcm.Length);
        if (size < Rate / 2 || size > MaxPcm || (size & 1) != 0) throw new IOException();
        Stream stdout = Console.OpenStandardOutput();
        using (var header = new BinaryWriter(stdout, Encoding.ASCII, true))
        {
            header.Write(Encoding.ASCII.GetBytes("RIFF"));
            header.Write(36 + size);
            header.Write(Encoding.ASCII.GetBytes("WAVEfmt "));
            header.Write(16);        // PCM format block length
            header.Write((short)1);  // pulse code modulation
            header.Write((short)1);  // mono
            header.Write(Rate);
            header.Write(Rate * 2);
            header.Write((short)2);  // block alignment
            header.Write((short)16);
            header.Write(Encoding.ASCII.GetBytes("data"));
            header.Write(size);
            header.Flush();
        }
        pcm.Position = 0;
        pcm.CopyTo(stdout);
        stdout.Flush();
    }

    [STAThread]
    private static int Main(string[] args)
    {
        if (args.Length != 1 || (args[0] != "check" && args[0] != "speak")) return 2;
        bool check = args[0] == "check";
        string text = null;
        if (!check)
        {
            try { text = ReadPlainText(); }
            catch (Exception) { return 3; }
        }
        try
        {
            using (var synth = new SpeechSynthesizer())
            {
                if (!SelectInstalledVoice(synth)) return 4;
                if (check)
                {
                    var stdout = Console.OpenStandardOutput();
                    byte[] record = Encoding.ASCII.GetBytes("{\"voice\":\"windows-zh-CN-huihui\",\"available\":true}\n");
                    stdout.Write(record, 0, record.Length);
                    stdout.Flush();
                    return 0;
                }
                using (var pcm = new CappedAudio())
                {
                    synth.SetOutputToAudioStream(pcm, new SpeechAudioFormatInfo(
                        Rate, AudioBitsPerSample.Sixteen, AudioChannel.Mono));
                    // This overload is plain text. Do not use SpeakSsml or PromptBuilder.
                    synth.Speak(text);
                    synth.SetOutputToNull();
                    WriteWave(pcm);
                }
            }
        }
        catch (Exception) { return 5; } // numeric failure only; no utterance logging
        return 0;
    }
}
