// SPDX-License-Identifier: Apache-2.0
#import <Foundation/Foundation.h>
#import <ImageIO/ImageIO.h>
#import <PDFKit/PDFKit.h>
#import <Vision/Vision.h>

static NSString *readPDF(NSData *data, size_t capacity) {
    PDFDocument *doc = [[PDFDocument alloc] initWithData:data];
    if (!doc || doc.isLocked) return nil;

    NSMutableString *text = [NSMutableString string];
    for (NSUInteger i = 0; i < MIN(doc.pageCount, 32) && text.length < capacity; i++) {
        @autoreleasepool {
            NSString *page = [doc pageAtIndex:i].string;
            if (page.length == 0) continue;
            [text appendString:[page substringToIndex:MIN(page.length, capacity)]];
            [text appendString:@"\n"];
        }
    }
    return text;
}

static NSString *readImage(NSData *data) {
    CGImageSourceRef image = CGImageSourceCreateWithData((__bridge CFDataRef)data, NULL);
    if (!image) return nil;
    NSDictionary *props = CFBridgingRelease(CGImageSourceCopyPropertiesAtIndex(image, 0, NULL));
    CFRelease(image);
    NSUInteger width = [props[(__bridge NSString *)kCGImagePropertyPixelWidth] unsignedIntegerValue];
    NSUInteger height = [props[(__bridge NSString *)kCGImagePropertyPixelHeight] unsignedIntegerValue];
    if (!width || !height || width > 32000000 / height) return nil;

    VNRecognizeTextRequest *request = [[VNRecognizeTextRequest alloc] init];
    request.recognitionLevel = VNRequestTextRecognitionLevelAccurate;
    if (@available(macOS 13.0, *)) request.automaticallyDetectsLanguage = YES;
    VNImageRequestHandler *handler = [[VNImageRequestHandler alloc] initWithData:data options:@{}];
    if (![handler performRequests:@[ request ] error:NULL]) return nil;
    NSMutableString *text = [NSMutableString string];
    for (VNRecognizedTextObservation *line in request.results) {
        NSString *candidate = [line topCandidates:1].firstObject.string;
        if (candidate.length) [text appendFormat:@"%@\n", candidate];
    }
    return text;
}

// Both buffers belong to the Rust caller and are valid only during this call.
size_t lino_extract_text(const uint8_t *bytes, size_t length, bool pdf, uint8_t *out, size_t capacity) {
    @autoreleasepool {
        @try {
            NSData *data = [NSData dataWithBytes:bytes length:length];
            NSString *text = pdf ? readPDF(data, capacity) : readImage(data);
            NSUInteger used = 0;
            [text getBytes:out maxLength:capacity usedLength:&used encoding:NSUTF8StringEncoding
                   options:0 range:NSMakeRange(0, text.length) remainingRange:NULL];
            return used;
        } @catch (NSException *exception) {
            // Do not let a document parse exception cross the Rust ABI.
            return 0;
        }
    }
}
